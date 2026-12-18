package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
)

type scheduleProbe struct {
	Tool    string   `json:"tool"`
	URL     string   `json:"url,omitempty"`
	Room    string   `json:"room,omitempty"`
	Task    string   `json:"task,omitempty"`
	Fields  []string `json:"fields"`
	OnEvent bool     `json:"onEvent,omitempty"`
}
type condition struct {
	Op       string      `json:"op"`
	Field    string      `json:"field,omitempty"`
	Value    any         `json:"value,omitempty"`
	From     any         `json:"from,omitempty"`
	Children []condition `json:"children,omitempty"`
}
type sample struct {
	Hash  string `json:"hash"`
	Since int64  `json:"sinceMS"`
}
type observationState struct {
	Samples     map[string]sample `json:"samples,omitempty"`
	Matched     bool              `json:"matched,omitempty"`
	Fingerprint string            `json:"fingerprint,omitempty"`
	Skipped     uint64            `json:"skipped"`
}

var errProbeDenied = errors.New("probe not authorized or not available")
var errProbeSchema = errors.New("invalid probe or condition")

func (q condition) validate(fields map[string]bool, depth int) error {
	if depth > 4 {
		return errProbeSchema
	}
	if q.Op == "all" || q.Op == "any" {
		if len(q.Children) < 1 || len(q.Children) > 8 || q.Field != "" || q.From != nil || q.Value != nil {
			return errProbeSchema
		}
		for _, c := range q.Children {
			if e := c.validate(fields, depth+1); e != nil {
				return e
			}
		}
		return nil
	}
	if !fields[q.Field] || len(q.Children) > 0 || q.Op != "transition" && q.From != nil {
		return errProbeSchema
	}
	switch q.Op {
	case "eq", "ne":
		if q.Value == nil {
			return errProbeSchema
		}
	case "transition":
		if q.From == nil || q.Value == nil {
			return errProbeSchema
		}
	case "gt", "lt", "stable_for":
		n, ok := q.Value.(float64)
		if !ok || q.Op == "stable_for" && (n < 1 || n > 2592000 || float64(int64(n)) != n) {
			return errProbeSchema
		}
	case "exists", "changed", "hash_changed":
		if q.Value != nil {
			return errProbeSchema
		}
	default:
		return errProbeSchema
	}
	return nil
}
func fingerprint(v any) string { b, _ := json.Marshal(v); return fmt.Sprintf("%x", sha256.Sum256(b)) }
func (q condition) match(data Obj, previous, current map[string]sample, now int64) bool {
	if q.Op == "any" || q.Op == "all" {
		all := q.Op == "all"
		for _, child := range q.Children {
			if child.match(data, previous, current, now) != all {
				return !all
			}
		}
		return all
	}
	x, ok := data[q.Field]
	if !ok {
		return false
	}
	old, seen := previous[q.Field]
	cur := current[q.Field]
	switch q.Op {
	case "exists":
		return true
	case "eq":
		return reflect.DeepEqual(x, q.Value)
	case "ne":
		return !reflect.DeepEqual(x, q.Value)
	case "gt", "lt":
		v, valid := x.(float64)
		n, numeric := q.Value.(float64)
		return valid && numeric && (q.Op == "gt" && v > n || q.Op == "lt" && v < n)
	case "changed", "hash_changed":
		return seen && old.Hash != cur.Hash
	case "transition":
		return seen && old.Hash == fingerprint(q.From) && reflect.DeepEqual(x, q.Value)
	case "stable_for":
		n, valid := q.Value.(float64)
		return valid && now-cur.Since >= int64(n)*1000
	}
	return false
}

// Update a private copy. Only advance the durable observation after a skip or
// valid terminal decision, so an endpoint failure cannot consume an edge.
func (j *scheduledJob) observe(data Obj, now int64) bool {
	previous := j.Observation
	cur := map[string]sample{}
	for k, v := range data {
		h := fingerprint(v)
		since := now
		if old, ok := previous.Samples[k]; ok && old.Hash == h {
			since = old.Since
		}
		cur[k] = sample{h, since}
	}
	match := j.Spec.Condition.match(data, previous.Samples, cur, now)
	h := fingerprint(data)
	wake := match && (!previous.Matched || previous.Fingerprint != h)
	j.Observation = observationState{cur, match, h, previous.Skipped}
	if !wake {
		j.Observation.Skipped++
	}
	return wake
}

func (a *App) taskSampleLocked(sid string, p *scheduleProbe) (Obj, error) {
	j, e := a.openRoomLocked(p.Room)
	if e != nil || !a.roomToolAllowedLocked(j, sid, "model") {
		return nil, errProbeDenied
	}
	caller, e := roomParticipant(j.Definition(), sid)
	if e != nil {
		return nil, errProbeDenied
	}
	rows, e := j.Tasks(caller)
	if e != nil {
		return nil, errProbeDenied
	}
	for _, t := range rows {
		if t.ID == p.Task {
			return Obj{"state": string(t.State), "revision": float64(t.Revision), "owner": t.Owner}, nil
		}
	}
	return nil, errProbeDenied
}

func (a *App) authorizeProbeLocked(s *Session, spec scheduleSpec) (*url.URL, Obj, error) {
	p := spec.Probe
	if p == nil {
		if spec.Condition != nil {
			return nil, nil, errProbeSchema
		}
		return nil, nil, nil
	}
	if len(p.Fields) == 0 || len(p.Fields) > 12 || spec.Condition == nil {
		return nil, nil, errProbeSchema
	}
	fields := map[string]bool{}
	for _, k := range p.Fields {
		if k == "" || len(k) > 128 || fields[k] || strings.Contains(k, "..") {
			return nil, nil, errProbeSchema
		}
		fields[k] = true
	}
	if e := spec.Condition.validate(fields, 0); e != nil {
		return nil, nil, e
	}
	switch p.Tool {
	case "sandbox_https_get":
		if p.Room != "" || p.Task != "" || p.OnEvent || !a.cfg.Sandbox.NetworkTools || !sessionToolAllowed(a.cfg, s, p.Tool) {
			return nil, nil, errProbeDenied
		}
		u, e := permittedURL(p.URL, a.cfg.Sandbox.AllowedHosts)
		return u, nil, e
	case "collab_task":
		if p.URL != "" || p.Room == "" || p.Task == "" {
			return nil, nil, errProbeSchema
		}
		for k := range fields {
			if k != "state" && k != "revision" && k != "owner" {
				return nil, nil, errProbeSchema
			}
		}
		data, e := a.taskSampleLocked(s.ID, p)
		return nil, data, e
	}
	return nil, nil, errProbeDenied
}

func projectSample(raw Obj, fields []string) (Obj, error) {
	out := Obj{}
	for _, k := range fields {
		var x any = raw
		found := true
		for _, part := range strings.Split(k, ".") {
			x, found = obj(x)[part]
			if !found {
				break
			}
		}
		if found {
			out[k] = x
		}
	}
	b, _ := json.Marshal(out)
	if len(b) > 8192 {
		return nil, errors.New("probe fields exceed 8 KiB")
	}
	return out, nil
}

func (a *App) probeSchedule(ctx context.Context, r *scheduledRun) (Obj, error) {
	a.mu.Lock()
	if ctx.Err() != nil || a.validateToolContextLocked(r.scope) != nil {
		a.mu.Unlock()
		return nil, errProbeDenied
	}
	u, data, e := a.authorizeProbeLocked(a.sessions[r.sid], r.job.Spec)
	a.mu.Unlock()
	if e != nil {
		return nil, e
	}
	if u != nil {
		raw, err := sandboxGET(ctx, u)
		if err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(raw), &data) != nil || data == nil {
			return nil, errors.New("expected a JSON object")
		}
	}
	return projectSample(data, r.job.Spec.Probe.Fields)
}

func (a *App) wakeTaskLocked(room, task string) {
	if task == "" {
		return
	}
	for _, s := range a.sessions {
		for _, j := range s.Schedules {
			p := j.Spec.Probe
			if !j.Paused && p != nil && p.OnEvent && p.Tool == "collab_task" && p.Room == room && p.Task == task {
				j.Next = 0
			}
		}
	}
}

// Recheck visibility before inference and publication. A task can be reassigned
// between the sample and a slow model response.
func (a *App) probeLiveLocked(r *scheduledRun) bool {
	s := a.sessions[r.sid]
	if s == nil || a.scheduleActive != r || s.Busy || a.acpOwners[r.sid] != "" || a.rewinding[r.sid] || len(s.Messages) != r.count || a.validateToolContextLocked(r.scope) != nil {
		return false
	}
	j := s.Schedules[r.job.ID]
	if j == nil || j.Run != r.job.Run {
		return false
	}
	_, data, e := a.authorizeProbeLocked(s, r.job.Spec)
	if e != nil {
		return false
	}
	if data != nil {
		selected, e := projectSample(data, r.job.Spec.Probe.Fields)
		if e != nil {
			return false
		}
		if fingerprint(selected) != r.job.Observation.Fingerprint {
			r.superseded = true
			return false
		}
	}
	return true
}
