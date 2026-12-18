//go:build sqlite && cgo

package main

import "testing"

func TestStaleSQLiteCannotResumeOrOverwriteRewind(t *testing.T) {
	dir := t.TempDir()
	a, e := newApp(dir, "sessions.json")
	if e != nil {
		t.Fatal(e)
	}
	s, e := a.create(dir, "local", "test", nil)
	if e != nil {
		t.Fatal(e)
	}
	a.addMessages(s.ID, Obj{"role": "user", "content": "earlier"})
	a.addMessages(s.ID, Obj{"role": "user", "content": "later"})
	b, e := newApp(dir, "sessions.json")
	if e != nil {
		t.Fatal(e)
	}
	if e = a.claimACPSession(s.ID, "first", nil); e != nil {
		t.Fatal(e)
	}
	a.mu.Lock()
	live := a.sessions[s.ID]
	live.Events = append(live.Events, Event{Kind: "user", Text: "later", Data: Obj{"messageId": "later", "_rewindCursor": "test-cursor", "_rewindSession": s.ID, "_rewindMessageIndex": "1"}})
	a.mu.Unlock()
	if _, e = a.rewindSession(s.ID, "first", "test-cursor"); e != nil {
		t.Fatal(e)
	}
	if e = b.claimACPSession(s.ID, "old", nil); e == nil {
		t.Fatal("stale resume accepted")
	}
	b.sessions[s.ID].Title = "stale write"
	if e = b.persist(); e == nil {
		t.Fatal("stale overwrite accepted")
	}
	delete(b.sessions, s.ID)
	if e = b.persist(); e == nil {
		t.Fatal("stale delete accepted")
	}
	c, e := newApp(dir, "sessions.json")
	if e != nil {
		t.Fatal(e)
	}
	fresh, e := c.get(s.ID)
	if e != nil || len(fresh.Messages) != 1 || fresh.HistoryRevision != 1 {
		t.Fatal(fresh, e)
	}
}
