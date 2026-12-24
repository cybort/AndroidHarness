package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type scheduleSpec struct {
	MaxSeconds int            `json:"maxSeconds,omitempty"`
	MaxCalls   uint64         `json:"maxCalls,omitempty"`
	Timeout    int            `json:"timeoutSeconds,omitempty"`
	Probe      *scheduleProbe `json:"probe,omitempty"`
	Condition  *condition     `json:"condition,omitempty"`
	Prompt     string         `json:"prompt"`
	Seconds    int            `json:"seconds"`
}
type scheduledJob struct {
	Metrics     scheduleMetrics  `json:"metrics"`
	Observation observationState `json:"observation"`
	ID          string           `json:"id"`
	Spec        scheduleSpec     `json:"spec"`
	Binding     string           `json:"binding"`
	Next        int64            `json:"next"`
	Paused      bool             `json:"paused"`
	Run         string           `json:"run,omitempty"`
	Last        string           `json:"last"`
	State       checkpointState  `json:"state,omitempty"`
	Notice      string           `json:"notice,omitempty"`
	Published   string           `json:"published,omitempty"`
	Runs        uint64           `json:"runs"`
	Calls       uint64           `json:"calls"`
}
type scheduledRun struct {
	superseded bool
	tick       int64
	started    time.Time
	usage      *scheduleUsage
	sid        string
	job        scheduledJob
	model      Model
	cancel     context.CancelFunc
	scope      toolContext
	count      int
}

func scheduleBinding(s *Session, c Config) string {
	b, _ := json.Marshal([]any{s.ID, s.Cwd, s.HistoryRevision, s.Profile, policyDigest(c)})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
func scheduleModel(s *Session, c Config) Model {
	if s.Profile != nil && s.Profile.Identity.Model != nil {
		return *s.Profile.Identity.Model
	}
	return c.Model
}
func (a *App) scheduleAction(sid, action, id string, raw Obj) (any, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[sid]
	if s == nil || s.Agent != "local" || a.acpOwners[sid] != "" || a.collabStopping {
		return nil, errors.New("requires a detached local session")
	}
	if action == "list" {
		return clone(s.Schedules), nil
	}
	if e := a.checkStoredSessionLocked(sid); e != nil {
		return nil, e
	}
	before := s.Schedules
	jobs := clone(before)
	if jobs == nil {
		jobs = map[string]*scheduledJob{}
	}
	j := jobs[id]
	if action != "create" && j == nil {
		return nil, errors.New("unknown schedule")
	}
	now := time.Now().Unix()
	switch action {
	case "create":
		var spec scheduleSpec
		b, _ := json.Marshal(raw)
		if strictScheduleJSON(string(b), &spec) != nil || len(jobs) >= 16 || strings.TrimSpace(spec.Prompt) == "" || len(spec.Prompt) > 8192 || spec.Seconds < 10 || spec.Seconds > 2592000 {
			return nil, errors.New("invalid schedule (max 16 per session, 10–2592000 seconds, 1–8192 prompt bytes)")
		}
		if spec.MaxSeconds != 0 && (spec.MaxSeconds < spec.Seconds || spec.MaxSeconds > 2592000) || spec.Timeout < 0 || spec.Timeout > 300 || spec.MaxCalls > 1000000 {
			return nil, errors.New("invalid schedule budget")
		}
		if len(b) > 16384 {
			return nil, errProbeSchema
		}
		if _, _, e := a.authorizeProbeLocked(s, spec); e != nil {
			return nil, e
		}
		model := scheduleModel(s, a.cfg)
		if model.BaseURL == "" || model.Name == "" {
			return nil, errors.New("configure a model first")
		}
		j = &scheduledJob{ID: uid(), Spec: spec, Next: now + int64(spec.Seconds), Binding: scheduleBinding(s, a.cfg), Last: "waiting"}
		jobs[j.ID] = j
	case "pause":
		j.Paused = true
		j.Last = "paused"
		j.Run = ""
	case "remove":
		delete(jobs, id)
	case "resume", "now":
		if j.Spec.MaxCalls > 0 && j.Calls >= j.Spec.MaxCalls {
			return nil, errors.New("model budget exhausted; create a new schedule")
		}
		if j.Run != "" || j.Binding != scheduleBinding(s, a.cfg) {
			return nil, errors.New("running or stale schedule; recreate if binding changed")
		}
		if action == "now" && j.Paused {
			return nil, errors.New("resume first")
		}
		j.Paused = false
		j.Next = now
		j.Last = "waiting"
		if action == "resume" {
			j.Next += int64(j.Spec.Seconds)
		}
	default:
		return nil, errors.New("unknown schedule action")
	}
	s.Schedules = jobs
	if e := a.persist(); e != nil {
		s.Schedules = before
		return nil, e
	}
	if run := a.scheduleActive; run != nil && run.sid == sid && run.job.ID == id && (action == "pause" || action == "remove") {
		run.cancel()
	}
	return clone(j), nil
}

func (a *App) scheduleLoop(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.scheduleTick(ctx, time.Now().Unix())
		}
	}
}

// Persist the reservation before releasing the lock. Coalesce missed intervals,
// and never attach a scheduled request to the foreground model's tool loop.
func (a *App) reserveSchedule(parent context.Context, now int64) (*scheduledRun, context.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if parent.Err() != nil || a.collabStopping || a.scheduleActive != nil || len(a.running) > 0 || a.collabWorkflow != nil || len(a.collabActive) > 0 {
		return nil, nil
	}
	var s *Session
	var job *scheduledJob
	for _, candidate := range a.sessions {
		if candidate.Busy || candidate.Agent != "local" || a.acpOwners[candidate.ID] != "" || a.rewinding[candidate.ID] {
			continue
		}
		for _, j := range candidate.Schedules {
			if !j.Paused && j.Run == "" && j.Next <= now && (job == nil || j.Next < job.Next) {
				job = j
				s = candidate
			}
		}
	}
	if job == nil {
		return nil, nil
	}
	old := *job
	if job.Spec.MaxCalls > 0 && job.Calls >= job.Spec.MaxCalls {
		job.Paused = true
		job.Last = "budget"
		_ = a.persist()
		return nil, nil
	}
	if job.Binding != scheduleBinding(s, a.cfg) || a.checkStoredSessionLocked(s.ID) != nil {
		job.Last = "stale"
		job.Paused = true
		_ = a.persist()
		return nil, nil
	}
	job.Run = uid()
	job.Runs++
	job.Last = "running"
	job.Next = now + int64(job.Spec.Seconds)
	if e := a.persist(); e != nil {
		*job = old
		job.Paused = true
		job.Last = "storage_error"
		return nil, nil
	}
	seconds := job.Spec.Timeout
	if seconds == 0 {
		seconds = 90
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(seconds)*time.Second)
	r := &scheduledRun{tick: now, started: time.Now(), sid: s.ID, job: clone(*job), model: scheduleModel(s, a.cfg), scope: bindToolContext(s, a.cfg), count: len(s.Messages), cancel: cancel}
	a.scheduleActive = r
	return r, ctx
}

func (a *App) scheduleTick(parent context.Context, now int64) {
	r, ctx := a.reserveSchedule(parent, now)
	if r == nil {
		return
	}
	defer r.cancel()
	request := scheduleInput{Task: r.job.Spec.Prompt, Checkpoint: r.job.State}
	if p := r.job.Spec.Probe; p != nil {
		data, e := a.probeSchedule(ctx, r)
		a.auditCall(r.sid, p.Tool, "schedule", "probe", Obj{"id": r.job.ID, "run": r.job.Run}, a.config(), e)
		if e != nil {
			a.finishSchedule(ctx, r, scheduleCommit{}, "", e)
			return
		}
		// Stability starts when the response is observable, after network latency.
		if !r.job.observe(data, time.Now().UnixMilli()) {
			a.finishSchedule(ctx, r, scheduleCommit{Mode: "skipped"}, "", nil)
			return
		}
		request.Observation = data
	}
	if !a.admitScheduleModel(ctx, r) {
		a.finishSchedule(ctx, r, scheduleCommit{}, "", errProbeDenied)
		return
	}
	data := request.encode()
	v, e := scheduleInference(ctx, r, data)
	a.finishSchedule(ctx, r, v, data, e)
}

func (a *App) finishSchedule(ctx context.Context, r *scheduledRun, v scheduleCommit, input string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.scheduleActive != r {
		return
	}
	live := err != nil || a.probeLiveLocked(r)
	a.scheduleActive = nil
	s := a.sessions[r.sid]
	if s == nil {
		return
	}
	j := s.Schedules[r.job.ID]
	if j == nil || j.Run != r.job.Run {
		return
	}
	old := *s
	prior := *j
	j.Run = ""
	j.Calls = r.job.Calls
	switch {
	case j.Binding != scheduleBinding(s, a.cfg) || a.validateToolContextLocked(r.scope) != nil:
		j.Paused = true
		j.Last = "stale"
	case ctx.Err() == context.DeadlineExceeded:
		j.Last = "timeout"
	case ctx.Err() != nil || s.Busy || len(s.Messages) != r.count || a.acpOwners[r.sid] != "":
		j.Last = "cancelled"
	case r.superseded:
		j.Last = "superseded"
		j.Next = 0
	case !live || errors.Is(err, errProbeDenied):
		j.Last = "revoked"
		j.Paused = true
	case err != nil:
		j.Last = "failed"
	default:
		j.Observation = r.job.Observation
		j.Last = v.Mode
		switch v.Mode {
		case "checkpoint":
			j.State = v.State
		case "summary", "full", "escalate":
			report := v.Content
			if v.Mode == "full" {
				report = input + "\n" + report
			}
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte(v.Mode+"\x00"+report)))
			if v.Mode == "escalate" {
				j.Paused = true
			}
			if digest == j.Published {
				j.Last = "duplicate"
				break
			}
			j.Published = digest
			if v.Notify || v.Mode == "escalate" {
				j.Notice = r.job.Run
			}
			text := "[Scheduled " + j.ID + " / " + v.Mode + " · untrusted report]\n" + report
			s.Messages = append(s.Messages, Obj{"role": "assistant", "content": text, "name": "keelterm_schedule"})
			s.Updated = time.Now().Format(time.RFC3339Nano)
			s.Events = append(s.Events, Event{Kind: "scheduled", At: s.Updated, Text: text, Data: Obj{"scheduleId": j.ID, "notify": v.Notify || v.Mode == "escalate"}})
		}
	}
	j.delayNext(r, prior)
	if e := a.persist(); e != nil {
		*s = old
		*j = prior
		j.Run = ""
		j.Last = "storage_error"
		j.Paused = true
	}
}
