package main

import (
	"context"
	"keelterm/collab"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestScheduledTaskProbe(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.WriteHeader(503)
			return
		}
		write(w, Obj{"choices": []Obj{{"message": Obj{"tool_calls": []Obj{commitCall(`{"mode":"summary","content":"claimed"}`)}}}}})
	}))
	defer server.Close()
	a, lead, worker, _ := collabFixture(t, server.URL)
	v, e := a.roomOperation("room", lead.ID, collab.Operation{Kind: "create", Task: &collab.TaskSpec{ID: "x", Title: "PRIVATE", Eligible: []string{"worker"}}})
	if e != nil {
		t.Fatal(e)
	}
	spec := Obj{"probe": Obj{"tool": "collab_task", "room": "room", "task": "x", "onEvent": true, "fields": []string{"state"}}, "condition": Obj{"op": "transition", "field": "state", "from": "ready", "value": "claimed"}}
	if _, e = a.scheduleAction(worker.ID, "create", "", Obj{"prompt": "x", "seconds": 60, "probe": spec["probe"], "condition": spec["condition"]}); e == nil {
		t.Fatal("room tool disabled")
	}
	j := newJob(t, a, lead.ID, spec)
	job := func() *scheduledJob { return a.sessions[lead.ID].Schedules[j.ID] }
	tick := func() { a.scheduleTick(context.Background(), job().Next) }
	for i := 0; i < 20; i++ {
		tick()
	}
	if calls.Load() != 0 || job().Observation.Skipped != 20 || len(a.sessions[lead.ID].Messages) > 0 {
		t.Fatal(job())
	}
	_, e = a.roomOperation("room", worker.ID, collab.Operation{Kind: "claim", TaskID: "x", Revision: v.(collab.Task).Revision})
	if e != nil || job().Next != 0 {
		t.Fatal(e, job())
	}
	tick()
	if job().Last != "failed" {
		t.Fatal(job())
	}
	tick()
	tick()
	if calls.Load() != 2 || len(a.sessions[lead.ID].Messages) != 1 {
		t.Fatal(job())
	}
	if len(buildWindow(context.Background(), a.sessions[lead.ID], "foo").Messages) != 0 {
		t.Fatal("scheduler leaked into reviewer")
	}
	if e = a.setRoomPaused("room", true); e != nil {
		t.Fatal(e)
	}
	tick()
	if !job().Paused || calls.Load() != 2 {
		t.Fatal("paused room", job())
	}
}
func TestScheduledConditions(t *testing.T) {
	data, e := projectSample(Obj{"job": Obj{"value": float64(5), "secret": "x"}}, []string{"job.value", "missing"})
	if e != nil || len(data) != 1 {
		t.Fatal(data, e)
	}
	if _, e = projectSample(Obj{"x": strings.Repeat("x", 9000)}, []string{"x"}); e == nil {
		t.Fatal("oversized")
	}
	k := "job.value"
	for _, op := range []string{"changed", "hash_changed", "stable_for", "transition", "eq", "ne", "gt", "lt", "exists"} {
		q := condition{Op: op, Field: k}
		switch op {
		case "stable_for":
			q.Value = float64(5)
		case "transition":
			q.From = float64(1)
			q.Value = float64(5)
		case "eq":
			q.Value = float64(5)
		case "ne", "gt":
			q.Value = float64(3)
		case "lt":
			q.Value = float64(6)
		}
		group := condition{Op: "all", Children: []condition{q, {Op: "any", Children: []condition{{Op: "exists", Field: k}}}}}
		if e := group.validate(map[string]bool{k: true}, 0); e != nil {
			t.Fatal(e)
		}
		j := scheduledJob{Spec: scheduleSpec{Condition: &group}}
		switch op {
		case "stable_for":
			j.observe(data, 1)
		case "changed", "hash_changed", "transition":
			j.observe(Obj{k: float64(1)}, 1)
		}
		if !j.observe(data, 8000) || j.observe(data, 9000) {
			t.Fatal(op)
		}
	}
}
func TestScheduledHTTPSPolicy(t *testing.T) {
	a, id := scheduleFixture(t, func(string) string { return "" })
	c := a.config()
	c.Sandbox.NetworkTools = true
	c.Sandbox.AllowedHosts = []string{"example.org"}
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	for _, u := range []string{"https://example.org/status", "http://example.org/status", "https://localhost/", "https://example.org/?token=secret"} {
		_, e := a.scheduleAction(id, "create", "", Obj{"prompt": "check", "seconds": 60, "probe": Obj{"tool": "sandbox_https_get", "url": u, "fields": []string{"status"}}, "condition": Obj{"op": "eq", "field": "status", "value": "done"}})
		if (e == nil) != (u == "https://example.org/status") {
			t.Fatal(u, e)
		}
	}
}

func TestScheduledTaskChangesDuringInference(t *testing.T) {
	a, lead, worker, _ := collabFixture(t, "http://localhost:1")
	task, e := a.roomOperation("room", lead.ID, collab.Operation{Kind: "create", Task: &collab.TaskSpec{ID: "y", Title: "y", Eligible: []string{"worker"}}})
	if e != nil {
		t.Fatal(e)
	}
	j := newJob(t, a, lead.ID, Obj{"probe": Obj{"tool": "collab_task", "room": "room", "task": "y", "fields": []string{"state"}}, "condition": Obj{"op": "exists", "field": "state"}})
	r, ctx := a.reserveSchedule(context.Background(), j.Next)
	if r == nil {
		t.Fatal("reservation")
	}
	defer r.cancel()
	data, e := a.probeSchedule(ctx, r)
	if e != nil || !r.job.observe(data, j.Next) {
		t.Fatal(data, e)
	}
	if _, e = a.roomOperation("room", worker.ID, collab.Operation{Kind: "claim", TaskID: "y", Revision: task.(collab.Task).Revision}); e != nil {
		t.Fatal(e)
	}
	a.finishSchedule(ctx, r, scheduleCommit{Mode: "summary", Content: "stale"}, "", nil)
	got := a.sessions[lead.ID].Schedules[j.ID]
	if got.Last != "superseded" || got.Next != 0 || got.Paused || len(a.sessions[lead.ID].Messages) > 0 {
		t.Fatal(got)
	}
}
