package main

import (
	"context"
	"encoding/json"
	"time"
)

type scheduleUsage struct {
	Prompt     int64 `json:"prompt_tokens"`
	Completion int64 `json:"completion_tokens"`
	Details    struct {
		Cached *int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

type scheduleMetrics struct {
	LastMS    int64          `json:"lastMS"`
	LastUsage *scheduleUsage `json:"lastUsage,omitempty"`
	Streak    int            `json:"backoffSteps"`
	Delay     int            `json:"delaySeconds"`
}

// Put the immutable task before both mutable objects. Provider-managed prefix
// caches can reuse those bytes without sharing a parent KV slot or session ID.
type scheduleInput struct {
	Task        string `json:"task"`
	Checkpoint  Obj    `json:"checkpoint"`
	Observation Obj    `json:"observation,omitempty"`
}

func (i scheduleInput) encode() string { b, _ := json.Marshal(i); return string(b) }

// A due check yields to foreground work. A new turn also preempts an active
// background request. Never use a session-wide cancel function for this.
func (a *App) preemptScheduleLocked() {
	if r := a.scheduleActive; r != nil {
		r.cancel()
	}
}

func (j *scheduledJob) delayNext(r *scheduledRun, prior scheduledJob) {
	j.Metrics.LastMS = time.Since(r.started).Milliseconds()
	j.Metrics.LastUsage = r.usage
	capSeconds := j.Spec.MaxSeconds
	if capSeconds == 0 {
		capSeconds = j.Spec.Seconds
	}
	quiet := j.Last == "failed" || j.Last == "timeout" || j.Last == "duplicate" || j.Last == "discard" || j.Last == "skipped" && prior.Observation.Fingerprint == j.Observation.Fingerprint
	if quiet && capSeconds > j.Spec.Seconds {
		j.Metrics.Streak = min(20, j.Metrics.Streak+1)
	} else {
		j.Metrics.Streak = 0
	}
	delay := min(int64(capSeconds), int64(j.Spec.Seconds)<<j.Metrics.Streak)
	j.Metrics.Delay = int(delay)
	// Do not overwrite a task event coalesced during the current check.
	if j.Next != 0 {
		j.Next = r.tick + delay
	}
	if j.Spec.MaxCalls > 0 && j.Calls >= j.Spec.MaxCalls {
		j.Paused = true
	}
}

// Count attempts before sending to the model. A crash, timeout or an operator
// pause cannot recover a spent call. Probe-only checks use no model budget.
func (a *App) admitScheduleModel(ctx context.Context, r *scheduledRun) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() != nil || !a.probeLiveLocked(r) {
		return false
	}
	j := a.sessions[r.sid].Schedules[r.job.ID]
	if j.Spec.MaxCalls > 0 && j.Calls >= j.Spec.MaxCalls {
		return false
	}
	j.Calls++
	if e := a.persist(); e != nil {
		j.Calls--
		return false
	}
	r.job.Calls = j.Calls
	return true
}
