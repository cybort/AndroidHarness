package main

import (
	"context"
	"encoding/json"
	"fmt"
	"keelterm/collab"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestScheduledFilteredStream(t *testing.T) {
	for _, reason := range []string{"content_filter", "length", "error", "", "stop", "tool_calls"} {
		t.Run("finish_"+reason, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				call := commitCall(`{"mode":"summary","content":"report"}`)
				call["index"] = 0
				b, _ := json.Marshal(Obj{"choices": []Obj{{"delta": Obj{"tool_calls": []Obj{call}}, "finish_reason": reason}}})
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", b)
			}))
			defer server.Close()
			r := &scheduledRun{model: Model{server.URL, "test", ""}}
			_, e := scheduleInference(context.Background(), r, "test")
			if (e == nil) != (reason == "tool_calls" || reason == "stop") {
				t.Fatal(reason, e)
			}
		})
	}
}

func TestScheduledHandoffAndSampleTime(t *testing.T) {
	a, lead, worker, _ := collabFixture(t, "http://localhost:1")
	// This room specifically authorizes handoffs to the worker.
	a.mu.Lock()
	journal, e := a.openRoomLocked("room")
	a.mu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	d := journal.Definition()
	d.ID = "handoff"
	d.Links[0].Kinds = append(d.Links[0].Kinds, collab.Handoff)
	if e = a.createRoom(d); e != nil {
		t.Fatal(e)
	}
	op := func(s *Session, o collab.Operation) any {
		t.Helper()
		v, e := a.roomOperation(d.ID, s.ID, o)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	task := op(lead, collab.Operation{Kind: "create", Task: &collab.TaskSpec{ID: "item", Title: "work", Eligible: []string{"lead", "worker"}}}).(collab.Task)
	task = op(lead, collab.Operation{Kind: "claim", TaskID: task.ID, Revision: task.Revision}).(collab.Task)
	j := newJob(t, a, lead.ID, Obj{"probe": Obj{"tool": "collab_task", "room": d.ID, "task": task.ID, "onEvent": true, "fields": []string{"owner"}}, "condition": Obj{"op": "stable_for", "field": "owner", "value": 10}})
	before := time.Now().UnixMilli()
	live := a.sessions[lead.ID].Schedules[j.ID]
	live.Next = 1
	a.scheduleTick(context.Background(), 1)
	since := live.Observation.Samples["owner"].Since
	if since < before || since > time.Now().UnixMilli() {
		t.Fatalf("tick time used as sample time %d", since)
	}
	snapshot := clone(*live)
	if snapshot.observe(Obj{"owner": "lead"}, since+9999) || !snapshot.observe(Obj{"owner": "lead"}, since+10000) {
		t.Fatal("stability boundary")
	}
	op(lead, collab.Operation{Kind: "send", Message: &collab.Request{ID: "offer", To: "worker", Kind: collab.Handoff, TaskID: task.ID, TaskRevision: task.Revision, Content: "take over"}})
	if live.Next == 0 {
		t.Fatal("offer changed task")
	}
	op(worker, collab.Operation{Kind: "handoff_accept", TaskID: "offer", Revision: task.Revision})
	if live.Next != 0 {
		t.Fatal("handoff failed to wake task")
	}
}
func TestScheduledCancelLastBudgetedCall(t *testing.T) {
	a, id := scheduleFixture(t, func(string) string { return "" })
	j := newJob(t, a, id, Obj{"maxCalls": 1})
	r, ctx := a.reserveSchedule(context.Background(), j.Next)
	if r == nil {
		t.Fatal("reservation")
	}
	defer r.cancel()
	if !a.admitScheduleModel(ctx, r) {
		t.Fatal("admission")
	}
	if _, e := a.scheduleAction(id, "pause", j.ID, nil); e != nil || ctx.Err() == nil {
		t.Fatal("cancel", e)
	}
	a.finishSchedule(ctx, r, scheduleCommit{Mode: "summary", Content: "late"}, "", nil)
	if len(a.sessions[id].Events) != 0 || a.sessions[id].Schedules[j.ID].Calls != 1 {
		t.Fatal("late publication or restored budget")
	}
}
