package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func commitCall(raw string) Obj {
	return Obj{"type": "function", "id": "call", "function": Obj{"name": "context_commit", "arguments": raw}}
}
func scheduleFixture(t *testing.T, handler func(string) string) (*App, string) {
	t.Helper()
	a := appTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body Obj
		if e := json.NewDecoder(req.Body).Decode(&body); e != nil {
			t.Error(e)
			return
		}
		ms, tools := arr(body["messages"]), arr(body["tools"])
		if len(ms) != 2 || len(tools) != 1 || obj(obj(tools[0])["function"])["name"] != "context_commit" {
			t.Error("unexpected context")
			return
		}
		input := str(obj(ms[1])["content"])
		if strings.Contains(input, "PRIVATE") {
			t.Error("history exposed")
		}
		raw := handler(input)
		write(w, Obj{"usage": Obj{"prompt_tokens": 110, "completion_tokens": 9, "prompt_tokens_details": Obj{"cached_tokens": 64}}, "choices": []Obj{{"message": Obj{"tool_calls": []Obj{commitCall(raw)}}}}})
	}))
	t.Cleanup(server.Close)
	c := a.config()
	c.Model = Model{server.URL, "test", ""}
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	s, e := a.create(a.dir, "local", "schedule", nil)
	if e != nil {
		t.Fatal(e)
	}
	a.addMessages(s.ID, Obj{"role": "user", "content": "PRIVATE"})
	return a, s.ID
}
func newJob(t *testing.T, a *App, id string, extra Obj) *scheduledJob {
	t.Helper()
	spec := Obj{"prompt": "check", "seconds": 60}
	for k, v := range extra {
		spec[k] = v
	}
	result, e := a.scheduleAction(id, "create", "", spec)
	if e != nil {
		t.Fatal(e)
	}
	return result.(*scheduledJob)
}
func TestScheduleProfileSave(t *testing.T) {
	a := appTest(t)
	s, err := a.create(a.dir, "local", "schedule", nil)
	if err != nil {
		t.Fatal(err)
	}
	j := newJob(t, a, s.ID, nil)
	if _, err := a.scheduleAction(s.ID, "pause", j.ID, nil); err != nil {
		t.Fatal(err)
	}

	c := a.config()
	c.Identities = []Identity{}
	c.Workspaces = []Workspace{}
	if err := a.saveConfig(c); err != nil {
		t.Fatal(err)
	}
	if got := a.config().PolicyRevision; got != c.PolicyRevision {
		t.Errorf("unchanged profile save advanced policy revision from %d to %d", c.PolicyRevision, got)
	}
	if _, err := a.scheduleAction(s.ID, "resume", j.ID, nil); err != nil {
		t.Fatal(err)
	}

	c.Identities = []Identity{{ID: "limited", Name: "Limited", Revision: 1}}
	if err := a.saveConfig(c); err != nil {
		t.Fatal(err)
	}
	if _, err := a.scheduleAction(s.ID, "resume", j.ID, nil); err == nil {
		t.Fatal("schedule survived an identity change")
	}
	c = a.config()
	c.Identities[0].AllowedTools = &[]string{}
	if err := a.saveConfig(c); err != nil {
		t.Fatal(err)
	}
	if got := a.config(); got.PolicyRevision != c.PolicyRevision+1 || got.Identities[0].Revision != 2 {
		t.Fatal("explicitly denying all tools must advance both revisions")
	}
}

func TestScheduledCheckpointIDs(t *testing.T) {
	const state = `{"lastId":9007199254740993,"nested":[18446744073709551615]}`
	var calls atomic.Int32
	a, id := scheduleFixture(t, func(input string) string {
		n := calls.Add(1)
		if n == 1 {
			return `{"mode":"checkpoint","state":` + state + `}`
		}
		t.Logf("request %d: %s", n, input)
		if input != `{"task":"check","checkpoint":`+state+`}` {
			t.Errorf("request %d: expected exact checkpoint %s", n, state)
		}
		return `{"mode":"discard"}`
	})
	j := newJob(t, a, id, nil)
	a.scheduleTick(context.Background(), j.Next)
	a.scheduleTick(context.Background(), j.Next+60)
	reopened, err := newApp(a.dir, "sessions.json")
	if err != nil {
		t.Fatal(err)
	}
	reopened.scheduleTick(context.Background(), j.Next+120)
	if got := calls.Load(); got != 3 {
		t.Fatalf("got %d requests, want 3", got)
	}
}

func TestScheduledContextBound(t *testing.T) {
	var count atomic.Int32
	a, id := scheduleFixture(t, func(input string) string {
		n := count.Add(1)
		if n <= 144 {
			if n%2 == 0 {
				return fmt.Sprintf(`{"mode":"checkpoint","state":{"seen":%d}}`, n)
			}
			return `{"mode":"discard"}`
		}
		if !strings.Contains(input, `"seen":144`) {
			t.Error("checkpoint missing")
		}
		if n < 147 {
			return `{"mode":"summary","content":"ready"}`
		}
		if n == 147 {
			return `{"mode":"full","content":"evidence"}`
		}
		return `{"mode":"escalate","content":"inspect"}`
	})
	a.sessions[id].ReviewCursor = reviewCursor{1, "opaque"}
	j := newJob(t, a, id, nil)
	tick := func(i int) { a.scheduleTick(context.Background(), j.Next+int64(i*60)) }
	for i := 0; i < 144; i++ {
		tick(i)
	}
	s := a.sessions[id]
	if len(s.Messages) != 1 || len(s.Events) != 0 || s.ReviewCursor.Last != "opaque" || s.Schedules[j.ID].Calls != 144 {
		t.Fatal(len(s.Messages), len(s.Events), s.Schedules[j.ID])
	}
	var e error
	a, e = newApp(a.dir, "sessions.json")
	if e != nil {
		t.Fatal(e)
	}
	for i := 144; i < 149; i++ {
		tick(i)
	}
	s = a.sessions[id]
	if len(s.Messages) != 4 || len(s.Events) != 3 || !s.Schedules[j.ID].Paused || count.Load() != 148 || !strings.Contains(s.Events[1].Text, "checkpoint") {
		t.Fatal(s.Events, count.Load())
	}
	fork, e := a.forkSession(id, "")
	if e != nil || len(fork.Schedules) > 0 {
		t.Fatal("copied schedule", e)
	}
}
func TestScheduledReservation(t *testing.T) {
	a, id := scheduleFixture(t, func(string) string { t.Error("unexpected call"); return "" })
	j := newJob(t, a, id, nil)
	r, ctx := a.reserveSchedule(context.Background(), j.Next+999)
	if r == nil {
		t.Fatal("not reserved")
	}
	defer r.cancel()
	a.scheduleTick(context.Background(), j.Next+999)
	b, e := newApp(a.dir, "sessions.json")
	if e != nil {
		t.Fatal(e)
	}
	if job := b.sessions[id].Schedules[j.ID]; !job.Paused || job.Last != "interrupted" {
		t.Fatal(job)
	}
	if _, e = a.scheduleAction(id, "pause", j.ID, nil); e != nil || ctx.Err() == nil {
		t.Fatal(e)
	}
	a.finishSchedule(ctx, r, scheduleCommit{Mode: "summary", Content: "late"}, "", nil)
	if len(a.sessions[id].Events) > 0 {
		t.Fatal("late commit")
	}
	if _, e = a.scheduleAction(id, "resume", j.ID, nil); e != nil {
		t.Fatal(e)
	}
	a.sessions[id].HistoryRevision++
	a.scheduleTick(context.Background(), time.Now().Unix()+100)
	if a.sessions[id].Schedules[j.ID].Last != "stale" {
		t.Fatal("rewound session remained eligible")
	}
}
func TestScheduledInvalid(t *testing.T) {
	for _, raw := range []string{`{"mode":"summary"}`, `{"mode":"discard","state":{}}`, `{"mode":"checkpoint","state":{"s":"` + strings.Repeat("x", 4096) + `"}}`, `{"mode":"unknown"}`, `{"mode":"discard","exec":"x"}`} {
		if _, e := parseCommit(Obj{"tool_calls": []any{commitCall(raw)}}); e == nil {
			t.Fatal("accepted invalid commit")
		}
	}
	if _, e := parseCommit(Obj{"tool_calls": []any{commitCall(`{"mode":"discard"}`), commitCall(`{"mode":"discard"}`)}}); e == nil {
		t.Fatal("multiple calls")
	}
}
