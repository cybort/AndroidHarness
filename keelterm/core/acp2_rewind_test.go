package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type rewindWire struct {
	in  *io.PipeWriter
	out chan RPC
}

func newRewindWire(t *testing.T, a *App) rewindWire {
	r, w := io.Pipe()
	rr, ww := io.Pipe()
	done := make(chan struct{})
	go func() { a.serveACP(r, ww); ww.Close(); close(done) }()
	out := make(chan RPC, 128)
	go func() { scan(rr, func(x RPC) { out <- x }); close(out) }()
	t.Cleanup(func() { w.Close(); rr.Close(); <-done })
	return rewindWire{w, out}
}
func (w rewindWire) send(t *testing.T, id int, method string, p Obj) {
	t.Helper()
	if err := json.NewEncoder(w.in).Encode(RPC{Version: "2.0", ID: json.RawMessage(fmt.Sprint(id)), Method: method, Params: p}); err != nil {
		t.Fatal(err)
	}
}
func (w rewindWire) until(t *testing.T, id int) (RPC, []Obj) {
	t.Helper()
	timeout := time.NewTimer(4 * time.Second)
	defer timeout.Stop()
	var updates []Obj
	for {
		select {
		case v, ok := <-w.out:
			if !ok {
				t.Fatal("ACP output closed")
			}
			if string(v.ID) == fmt.Sprint(id) {
				return v, updates
			}
			if u := obj(v.Params["update"]); u != nil {
				updates = append(updates, u)
			}
		case <-timeout.C:
			t.Fatalf("timeout awaiting RPC %d", id)
		}
	}
}
func (w rewindWire) idle(t *testing.T) {
	t.Helper()
	timeout := time.NewTimer(4 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case v, ok := <-w.out:
			if !ok {
				t.Fatal("ACP output closed")
			}
			if obj(v.Params["update"])["state"] == "idle" {
				return
			}
		case <-timeout.C:
			t.Fatal("timeout awaiting idle")
		}
	}
}
func rewindCursor(t *testing.T, repl RPC, updates []Obj) string {
	t.Helper()
	mid := str(obj(repl.Result)["messageId"])
	seen := false
	for _, u := range updates {
		if u["sessionUpdate"] == "user_message" && u["messageId"] == mid {
			seen = true
		}
		if u["sessionUpdate"] == "cursor_update" && obj(u["anchor"])["messageId"] == mid {
			if !seen || obj(u["anchor"])["position"] != "before" || obj(u["capabilities"])["rewind"] == nil {
				t.Fatal("bad cursor", updates)
			}
			return str(u["cursorId"])
		}
	}
	t.Fatal("no cursor", updates)
	return ""
}
func TestACP2RewindCancelsForegroundBeforeUpdate(t *testing.T) {
	a := appTest(t)
	blocked := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "prompt C") {
			close(blocked)
			<-r.Context().Done()
			return
		}
		write(w, Obj{"choices": []Obj{{"message": Obj{"content": "answer"}}}})
	}))
	defer server.Close()
	c := a.config()
	c.Model = Model{server.URL, "fixture", ""}
	if err := a.saveConfig(c); err != nil {
		t.Fatal(err)
	}
	w := newRewindWire(t, a)
	w.send(t, 1, "initialize", Obj{"protocolVersion": 2, "capabilities": Obj{"session": Obj{"rewind": Obj{}}}})
	w.until(t, 1)
	w.send(t, 2, "session/new", Obj{"cwd": a.dir})
	reply, _ := w.until(t, 2)
	sid := str(obj(reply.Result)["sessionId"])
	prompt := func(id int, label string) (RPC, []Obj) {
		w.send(t, id, "session/prompt", Obj{"sessionId": sid, "idempotencyKey": label, "prompt": []Obj{{"type": "text", "text": "prompt " + label}}})
		return w.until(t, id)
	}
	r, u := prompt(3, "A")
	cursorA := rewindCursor(t, r, u)
	w.idle(t)
	r, u = prompt(4, "B")
	cursorB := rewindCursor(t, r, u)
	w.idle(t)
	r, u = prompt(5, "C")
	cursorC := rewindCursor(t, r, u)
	select {
	case <-blocked:
	case <-time.After(4 * time.Second):
		t.Fatal("model did not block")
	}
	w.send(t, 6, "session/prompt", Obj{"sessionId": sid, "prompt": []Obj{{"type": "text", "text": "queued"}}})
	w.send(t, 7, "session/rewind", Obj{"sessionId": sid, "cursorId": cursorC})
	r, u = w.until(t, 6)
	if r.Error == nil || r.Error.Code != -32800 {
		t.Fatal("queued prompt was not discarded")
	}
	r, u = w.until(t, 7)
	if r.Error != nil {
		t.Fatal(r.Error)
	}
	order := []string{}
	for _, x := range u {
		if x["state"] == "idle" && x["stopReason"] == "cancelled" {
			order = append(order, "idle")
		}
		if x["sessionUpdate"] == "session_rewound" && x["cursorId"] == cursorC {
			order = append(order, "rewound")
		}
	}
	if strings.Join(order, ",") != "idle,rewound" {
		t.Fatal(order, u)
	}
	s, _ := a.get(sid)
	if s.HistoryRevision != 1 || len(s.Messages) != 4 || str(s.Messages[2]["content"]) != "prompt B" {
		t.Fatal(s.Messages, s.HistoryRevision)
	}
	w.send(t, 8, "session/rewind", Obj{"sessionId": sid, "cursorId": cursorC})
	if r, _ = w.until(t, 8); r.Error == nil {
		t.Fatal("stale cursor reused")
	}
	w.send(t, 9, "session/close", Obj{"sessionId": sid})
	w.until(t, 9)
	w.send(t, 10, "session/resume", Obj{"sessionId": sid, "cwd": a.dir, "replayFrom": Obj{"type": "start"}})
	r, u = w.until(t, 10)
	if r.Error != nil {
		t.Fatal(r.Error)
	}
	cursors := map[string]bool{}
	for _, x := range u {
		if x["sessionUpdate"] == "session_rewound" {
			t.Fatal("rewind notification replayed")
		}
		if x["sessionUpdate"] == "cursor_update" {
			cursors[str(x["cursorId"])] = true
		}
	}
	if !cursors[cursorA] || !cursors[cursorB] || cursors[cursorC] {
		t.Fatal(cursors)
	}
	w.send(t, 11, "session/rewind", Obj{"sessionId": sid, "cursorId": cursorB})
	if r, _ = w.until(t, 11); r.Error != nil {
		t.Fatal(r.Error)
	}
	s, _ = a.get(sid)
	if len(s.Messages) != 2 || str(s.Messages[0]["content"]) != "prompt A" {
		t.Fatal(s.Messages)
	}
}
func TestACPRewindRequiresV2Capability(t *testing.T) {
	for _, x := range []struct {
		name    string
		version int
		rewind  any
	}{
		{"v1", 1, Obj{}}, {"v2/omitted", 2, nil}, {"v2/bool", 2, true},
	} {
		t.Run(x.name, func(t *testing.T) {
			a := appTest(t)
			w := newRewindWire(t, a)
			w.send(t, 1, "initialize", Obj{"protocolVersion": x.version, "capabilities": Obj{"session": Obj{"rewind": x.rewind}}})
			w.until(t, 1)
			w.send(t, 2, "session/new", Obj{"cwd": a.dir, "mcpServers": []Obj{}})
			r, _ := w.until(t, 2)
			if r.Error != nil {
				t.Fatal(r.Error)
			}
			sid := str(obj(r.Result)["sessionId"])
			w.send(t, 3, "session/rewind", Obj{"sessionId": sid, "cursorId": "forged"})
			r, u := w.until(t, 3)
			if r.Error == nil || len(u) > 0 {
				t.Fatal(r, u)
			}
		})
	}
}
