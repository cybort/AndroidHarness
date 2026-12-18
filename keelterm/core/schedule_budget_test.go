package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestScheduledBudgetAndPrefix(t *testing.T) {
	a, id := scheduleFixture(t, func(string) string { return `{"mode":"discard"}` })
	j := newJob(t, a, id, Obj{"maxSeconds": 240, "maxCalls": 3})
	for i, want := range []int{120, 240, 240} {
		now := a.sessions[id].Schedules[j.ID].Next
		a.scheduleTick(context.Background(), now)
		got := a.sessions[id].Schedules[j.ID]
		if u := got.Metrics.LastUsage; u == nil || u.Details.Cached == nil || *u.Details.Cached != 64 {
			t.Fatal("missing cache telemetry")
		}
		if got.Next != now+int64(want) || got.Paused != (i == 2) || got.Calls != uint64(i+1) {
			t.Fatal(got)
		}
	}
	if _, e := a.scheduleAction(id, "resume", j.ID, nil); e == nil {
		t.Fatal("reset budget")
	}
	input := scheduleInput{Task: "stable prefix", Checkpoint: Obj{"value": "x"}}
	first := input.encode()
	input.Checkpoint = Obj{"value": "y"}
	if !strings.HasPrefix(first, `{"task":"stable prefix","checkpoint":`) || first == input.encode() {
		t.Fatal(first)
	}
}

func TestScheduledForegroundPreemption(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	a, id := scheduleFixture(t, func(string) string { close(entered); <-release; return `{"mode":"summary","content":"stale"}` })
	other, e := a.create(a.dir, "local", "foreground", nil)
	if e != nil {
		t.Fatal(e)
	}
	j := newJob(t, a, id, nil)
	go func() { defer close(done); a.scheduleTick(context.Background(), j.Next) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("no model call")
	}
	ctx, e := a.begin(other.ID)
	close(release)
	if e != nil {
		t.Fatal(e)
	}
	defer a.end(other.ID)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("preempt timeout")
	}
	a.scheduleTick(context.Background(), j.Next+999)
	got := a.sessions[id].Schedules[j.ID]
	if ctx.Err() != nil || got.Last != "cancelled" || got.Calls != 1 || len(a.sessions[id].Events) != 0 {
		t.Fatal(got)
	}
}

func TestScheduledOperatorAPI(t *testing.T) {
	var calls atomic.Int32
	a, id := scheduleFixture(t, func(string) string { calls.Add(1); return `{"mode":"summary","content":"test"}` })
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- a.serveGUIContext(ctx, 0, true, func(s string) { ready <- s }) }()
	defer func() {
		cancel()
		select {
		case e := <-done:
			if e != nil {
				t.Error(e)
			}
		case <-time.After(5 * time.Second):
			t.Error("shutdown timeout")
		}
	}()
	var url string
	select {
	case url = <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("startup timeout")
	}
	post := func(token string, p Obj, want int) Obj {
		t.Helper()
		p["id"] = id
		b, _ := json.Marshal(p)
		req, _ := http.NewRequest("POST", url+"/api/schedule", strings.NewReader(string(b)))
		req.Header.Set("Authorization", "Bearer "+token)
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatal(res.StatusCode, p)
		}
		var data Obj
		if want == 200 {
			if e = json.NewDecoder(res.Body).Decode(&data); e != nil {
				t.Fatal(e)
			}
		}
		return data
	}
	post("bad", Obj{"action": "list"}, 403)
	post(a.token, Obj{"action": "create", "spec": Obj{"prompt": "check", "seconds": 60, "probe": Obj{}}}, 400)
	job := post(a.token, Obj{"action": "create", "spec": Obj{"prompt": "check", "seconds": 60, "maxCalls": 1}}, 200)
	post(a.token, Obj{"action": "now", "job": job["id"]}, 200)
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		jobs := post(a.token, Obj{"action": "list"}, 200)
		if obj(jobs[str(job["id"])])["last"] == "summary" && calls.Load() == 1 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("timer failed")
}
