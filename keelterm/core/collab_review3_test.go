package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"keelterm/collab"
)

func TestCancelledTaskFencesPendingAndManualDispatch(t *testing.T) {
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		write(w, Obj{"choices": []Obj{{"message": Obj{"content": "ok"}}}})
	}))
	defer model.Close()
	a, lead, worker, _ := collabFixture(t, model.URL)
	op := func(s *Session, o collab.Operation) (any, error) { return a.roomOperation("room", s.ID, o) }
	must := func(s *Session, o collab.Operation) any {
		t.Helper()
		v, e := op(s, o)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	task := must(lead, collab.Operation{Kind: "create", Task: &collab.TaskSpec{ID: "task", Title: "task", Eligible: []string{"lead", "worker"}}}).(collab.Task)
	if _, e := a.begin(worker.ID); e != nil {
		t.Fatal(e)
	}
	send := func(id string, d collab.Delivery, taskID string) {
		must(lead, collab.Operation{Kind: "send", Message: &collab.Request{ID: id, To: "worker", Kind: collab.Prompt, Delivery: d, Content: "example", TaskID: taskID}})
	}
	send("pending", collab.Immediate, task.ID)
	send("manual", collab.Queued, task.ID)
	send("unrelated", collab.Immediate, "")
	a.mu.Lock()
	if len(a.collabPending) != 2 {
		t.Error("fixture did not queue two intents")
	}
	a.mu.Unlock()
	task = must(lead, collab.Operation{Kind: "cancel_task", TaskID: task.ID, Revision: task.Revision}).(collab.Task)
	a.mu.Lock()
	if len(a.collabPending) != 1 || a.collabPending[0].Message != "unrelated" {
		t.Error("cancellation must remove only the linked pending intent")
	}
	a.mu.Unlock()
	for _, id := range []string{"pending", "manual"} {
		if _, e := op(worker, collab.Operation{Kind: "dispatch", TaskID: id}); e == nil || !strings.Contains(e.Error(), "cancelled") {
			t.Fatalf("old dispatch %s: %v", id, e)
		}
	}
	must(lead, collab.Operation{Kind: "requeue", TaskID: task.ID, Revision: task.Revision})
	a.end(worker.ID)
	a.kickCollab()
	waitCollab(t, a, lead, func(_ Obj) bool { return calls.Load() == 1 })
	if _, e := op(worker, collab.Operation{Kind: "dispatch", TaskID: "manual"}); e == nil || !strings.Contains(e.Error(), "send a new request") {
		t.Fatalf("old intent after requeue: %v", e)
	}
	send("fresh", collab.Queued, task.ID)
	must(worker, collab.Operation{Kind: "dispatch", TaskID: "fresh"})
	waitCollab(t, a, lead, func(_ Obj) bool { return calls.Load() == 2 })
}

func TestDuplicateImmediateDoesNotRenewExpiredIntent(t *testing.T) {
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		write(w, Obj{"choices": []Obj{{"message": Obj{"content": "ok"}}}})
	}))
	defer model.Close()
	a, lead, worker, _ := collabFixture(t, model.URL)
	if _, e := a.begin(worker.ID); e != nil {
		t.Fatal(e)
	}
	o := collab.Operation{Kind: "send", Message: &collab.Request{ID: "retry", To: "worker", Kind: collab.Prompt, Delivery: collab.Immediate, Content: "notes"}}
	if _, e := a.roomOperation("room", lead.ID, o); e != nil {
		t.Fatal(e)
	}
	a.mu.Lock()
	if len(a.collabPending) != 1 {
		a.mu.Unlock()
		t.Fatal("fixture did not queue the intent")
	}
	a.collabPending[0].Expires = time.Now().Add(-time.Second)
	a.mu.Unlock()
	a.end(worker.ID)
	a.kickCollab()
	v, e := a.roomOperation("room", lead.ID, o)
	if e != nil || v.(Obj)["dispatch"] != "duplicate" || calls.Load() != 0 {
		t.Fatalf("duplicate: %v %v calls=%d", v, e, calls.Load())
	}
	conflict := *o.Message
	conflict.Content = "different"
	if _, e = a.roomOperation("room", lead.ID, collab.Operation{Kind: "send", Message: &conflict}); e == nil {
		t.Fatal("conflicting id accepted")
	}
	a.mu.Lock()
	if len(a.collabPending) != 0 || len(a.collabActive) != 0 {
		t.Error("duplicate created executable work")
	}
	a.mu.Unlock()
	if _, e = a.roomOperation("room", worker.ID, collab.Operation{Kind: "dispatch", TaskID: "retry"}); e != nil {
		t.Fatal(e)
	}
	waitCollab(t, a, lead, func(_ Obj) bool { return calls.Load() == 1 })
}

func TestArchiveObsoleteRoomReleasesSlotAndPreservesJournal(t *testing.T) {
	a, lead, worker, _ := collabFixture(t, "")
	a.mu.Lock()
	j, e := a.openRoomLocked("room")
	a.mu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	d := j.Definition()
	if _, e = a.roomOperation("room", lead.ID, collab.Operation{Kind: "send", Message: &collab.Request{ID: "historic", To: "worker", Kind: collab.Message, Content: "historic note"}}); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 31; i++ {
		copy := d
		copy.ID = "copy-" + string(rune('a'+i/16)) + string(rune('a'+i%16))
		if e = a.createRoom(copy); e != nil {
			t.Fatal(e)
		}
	}
	next := d
	next.ID = "new-room"
	if e = a.createRoom(next); e == nil {
		t.Fatal("room cap missing")
	}
	if e = a.archiveRoom("room"); e == nil {
		t.Fatal("valid unpaused room archived")
	}
	a.mu.Lock()
	old := a.sessions[worker.ID]
	delete(a.sessions, worker.ID)
	a.collabPending = []pendingCollab{{Room: "room", Message: "obsolete"}, {Room: "copy-aa", Message: "keep"}}
	a.collabScopes = map[string]collabScope{"gone": {Room: "room"}, "keep": {Room: "copy-aa"}}
	a.collabActive = map[string]collabJob{worker.ID: {Room: "room"}}
	a.mu.Unlock()
	if e = a.archiveRoom("room"); e == nil {
		t.Fatal("archived a room with unfinished result")
	}
	a.mu.Lock()
	delete(a.collabActive, worker.ID)
	a.mu.Unlock()
	if e = a.archiveRoom("room"); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(a.collaborationDir(), "room.json")); !os.IsNotExist(e) {
		t.Fatalf("old journal still live: %v", e)
	}
	archived, e := collab.OpenJournal(a.archivedRoomPath("room"))
	if e != nil {
		t.Fatal(e)
	}
	history, e := archived.Inbox("worker", 0, 5)
	if e != nil || len(history) != 1 || history[0].ID != "historic" {
		t.Fatalf("archive lost history: %v %v", history, e)
	}
	a.mu.Lock()
	a.sessions[worker.ID] = old
	if len(a.collabPending) != 1 || a.collabPending[0].Message != "keep" || len(a.collabScopes) != 1 || a.collabScopes["keep"].Room != "copy-aa" {
		t.Error("archive queue or scope cleanup incorrect")
	}
	a.mu.Unlock()
	if e = a.createRoom(d); e == nil || !strings.Contains(e.Error(), "archived") {
		t.Fatalf("archived ID could be rebound: %v", e)
	}
	if e = a.createRoom(next); e != nil {
		t.Fatalf("slot was not reclaimed: %v", e)
	}
}
