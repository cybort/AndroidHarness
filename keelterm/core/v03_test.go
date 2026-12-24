package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStreamedToolFragments(t *testing.T) {
	frames := []string{`{"choices":[{"delta":{"reasoning_content":"think"}}]}`, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"platform_","arguments":"{"}}]}}]}`, `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"info","arguments":"}"}}]},"finish_reason":"tool_calls"}]}`, `data: [DONE]`}
	var b strings.Builder
	for _, x := range frames {
		if !strings.HasPrefix(x, "data:") {
			b.WriteString("data: ")
		}
		b.WriteString(x + "\r\n\r\n")
	}
	r := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(b.String()))}
	var emitted strings.Builder
	m, streamed, e := modelResponse(r, func(k, s string) { emitted.WriteString(s) })
	if e != nil || !streamed {
		t.Fatal(e)
	}
	f := obj(obj(arr(m["tool_calls"])[0])["function"])
	if f["name"] != "platform_info" || f["arguments"] != "{}" || emitted.String() != "think" {
		t.Fatalf("bad stream %+v %s", m, emitted.String())
	}
}
func TestInterruptedStream(t *testing.T) {
	r := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"))}
	_, _, e := modelResponse(r, func(string, string) {})
	if e == nil {
		t.Fatal("accepted interrupted stream")
	}
}
func TestSessionEventResume(t *testing.T) {
	a := appTest(t)
	s, _ := a.create(a.dir, "local", "x", nil)
	a.emit(s.ID, "user", "first", nil)
	a.emit(s.ID, "assistant_chunk", "second", nil)
	h := httptest.NewServer(http.HandlerFunc(a.eventsHTTP))
	defer h.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", h.URL+"?id="+s.ID+"&cursor=1", nil)
	r, e := http.DefaultClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Body.Close()
	e = readSSE(r.Body, func(s string) error {
		var p Obj
		_ = json.Unmarshal([]byte(s), &p)
		if p["next"] != float64(2) || len(arr(p["events"])) != 1 || obj(arr(p["events"])[0])["text"] != "second" {
			t.Fatalf("bad resume: %v", p)
		}
		return errStreamDone
	})
	if e != errStreamDone {
		t.Fatal(e)
	}
}
func TestMCPEndToEndHTTP(t *testing.T) {
	a := appTest(t)
	var initialized atomic.Bool
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			w.WriteHeader(200)
			return
		}
		var q RPC
		_ = json.NewDecoder(r.Body).Decode(&q)
		if q.Method == "server/discover" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if q.Method != "initialize" && r.Header.Get("Mcp-Session-Id") != "session-1" {
			t.Error("missing session header")
		}
		var result Obj
		switch q.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "session-1")
			result = Obj{"protocolVersion": "2025-11-25", "capabilities": Obj{"tools": Obj{}}}
		case "notifications/initialized":
			initialized.Store(true)
			w.WriteHeader(202)
			return
		case "tools/list":
			if !initialized.Load() {
				t.Error("no init notification")
			}
			if q.Params["cursor"] == nil {
				result = Obj{"tools": []Obj{{"name": "allowed", "description": "tool", "inputSchema": Obj{"type": "object"}}}, "nextCursor": "next"}
			} else {
				result = Obj{"tools": []Obj{{"name": "hidden", "inputSchema": Obj{"type": "object"}}}}
			}
		case "tools/call":
			if q.Params["name"] != "allowed" {
				t.Error("wrong tool")
			}
			result = Obj{"content": []Obj{{"type": "text", "text": "MCP OK"}}, "isError": false}
		default:
			t.Errorf("unexpected %s", q.Method)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		b, _ := json.Marshal(RPC{Version: "2.0", ID: q.ID, Result: result})
		fmt.Fprintf(w, "data: %s\n\n", b)
	}))
	defer h.Close()
	c := a.config()
	c.Sandbox.AllowRemoteMCP = true
	c.MCPServers = []MCPConfig{{Name: "test", Transport: "http", URL: h.URL, Enabled: true, AllowModel: true, AllowACP: true, Tools: []string{"allowed"}}}
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	s, _ := a.create(a.dir, "local", "x", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	imported, clients := a.importMCP(ctx, s, c)
	defer func() {
		for _, m := range clients {
			m.close()
		}
	}()
	if len(imported) != 1 {
		t.Fatal(imported)
	}
	out, e := imported["mcp_test_allowed"].call(ctx, Obj{})
	if e != nil || !strings.Contains(out, "MCP OK") {
		t.Fatal(out, e)
	}
	if _, e = a.approveInbound([]any{Obj{"name": "test", "type": "http", "url": h.URL, "headers": []any{}}}); e != nil {
		t.Fatal(e)
	}
	if _, e = a.approveInbound([]any{Obj{"name": "test", "type": "http", "url": "https://unapproved.invalid"}}); e == nil {
		t.Fatal("unapproved endpoint")
	}
}
func TestMCPStdio(t *testing.T) {
	cwd, _ := os.Getwd()
	path := filepath.Join(cwd, "examples", "mock-mcp.py")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m, e := newMCP(ctx, MCPConfig{Name: "test", Transport: "stdio", Command: "python3", Args: []string{path}}, cwd)
	if e != nil {
		t.Fatal(e)
	}
	defer m.close()
	v, e := m.list(ctx, "tools/list", "tools")
	if e != nil || len(v) != 1 {
		t.Fatal(v, e)
	}
	r, e := m.call(ctx, "tools/call", Obj{"name": "echo", "arguments": Obj{"value": "hello"}})
	if e != nil || !strings.Contains(fmt.Sprint(r), "hello") {
		t.Fatal(r, e)
	}
}
func TestPTY(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runtime PTY validation on Linux")
	}
	a := appTest(t)
	s, _ := a.create(a.dir, "local", "x", nil)
	r, e := a.terminalStart(s.ID)
	if e != nil {
		t.Fatal(e)
	}
	id := str(r["id"])
	term := a.terminalGet(id)
	defer term.p.Close()
	if e = term.p.Resize(91, 27); e != nil {
		t.Fatal(e)
	}
	_, e = term.p.Write([]byte("stty size; printf 'KEEL_PTY_%s\\n' OK; exit\n"))
	if e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		term.mu.Lock()
		out, done := string(term.output), !term.exitedAt.IsZero()
		term.mu.Unlock()
		if done {
			if !strings.Contains(out, "27 91") || !strings.Contains(out, "KEEL_PTY_OK") {
				t.Fatalf("PTY output %q", out)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("PTY timeout")
}

func TestACP2SessionListWorkspace(t *testing.T) {
	a := appTest(t)
	w := newRewindWire(t, a)
	id := 0
	call := func(t *testing.T, method string, params Obj) Obj {
		t.Helper()
		id++
		w.send(t, id, method, params)
		r, _ := w.until(t, id)
		if r.Error != nil {
			t.Fatalf("%s: %v", method, r.Error)
		}
		return obj(r.Result)
	}
	call(t, "initialize", Obj{"protocolVersion": 2})
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	newSession := func(cwd string) string {
		return str(call(t, "session/new", Obj{"cwd": cwd, "mcpServers": []Obj{}})["sessionId"])
	}
	first, second := newSession(root), newSession(t.TempDir())
	check := func(t *testing.T, params Obj, want ...string) {
		t.Helper()
		var got []string
		for _, session := range arr(call(t, "session/list", params)["sessions"]) {
			got = append(got, str(obj(session)["sessionId"]))
		}
		t.Logf("session/list %v: %d sessions", params, len(got))
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("session/list %v: got %v, want %v", params, got, want)
		}
	}
	check(t, Obj{"cwd": root}, first)
	check(t, Obj{"cwd": root + string(filepath.Separator)}, first)
	check(t, Obj{"cwd": filepath.Join(root, "missing")})
	check(t, Obj{}, first, second)
	check(t, Obj{"cwd": ""}, first, second)
	t.Run("symlink", func(t *testing.T) {
		alias := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(root, alias); err != nil {
			t.Skip(err)
		}
		check(t, Obj{"cwd": alias}, first)
		a.mu.Lock()
		a.sessions["legacy"] = &Session{ID: "legacy", Cwd: alias}
		a.mu.Unlock()
		check(t, Obj{"cwd": alias}, first, "legacy")
	})
}

func TestACP2QueueReplay(t *testing.T) {
	a := appTest(t)
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		write(w, Obj{"choices": []Obj{{"message": Obj{"content": "finished"}}}})
	}))
	defer h.Close()
	c := a.config()
	c.Model = Model{h.URL, "mock", ""}
	_ = a.saveConfig(c)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan struct{})
	go func() { a.serveACP(inR, outW); outW.Close(); close(done) }()
	defer func() { inW.Close(); outR.Close(); <-done }()
	replies := make(chan RPC, 64)
	go scan(outR, func(r RPC) { replies <- r })
	send := func(id int, method string, p Obj) {
		q := RPC{Version: "2.0", Method: method, Params: p}
		if id > 0 {
			q.ID = json.RawMessage(fmt.Sprint(id))
		}
		b, _ := json.Marshal(q)
		_, _ = inW.Write(append(b, '\n'))
	}
	recv := func(pred func(RPC) bool) RPC {
		t.Helper()
		timer := time.NewTimer(4 * time.Second)
		defer timer.Stop()
		for {
			select {
			case r := <-replies:
				if pred(r) {
					return r
				}
			case <-timer.C:
				t.Fatal("RPC timeout")
				return RPC{}
			}
		}
	}
	reply := func(id int) RPC { return recv(func(r RPC) bool { return string(r.ID) == fmt.Sprint(id) }) }
	send(1, "initialize", Obj{"protocolVersion": 2, "info": Obj{"name": "test", "version": "1"}, "capabilities": Obj{}})
	if obj(reply(1).Result)["protocolVersion"] != float64(2) {
		t.Fatal("not v2")
	}
	send(2, "session/new", Obj{"cwd": a.dir})
	id := str(obj(reply(2).Result)["sessionId"])
	if id == "" {
		t.Fatal("missing id")
	}
	send(3, "session/prompt", Obj{"sessionId": id, "prompt": []Obj{{"type": "text", "text": "one"}}, "idempotencyKey": "1"})
	mid := str(obj(reply(3).Result)["messageId"])
	if mid == "" {
		t.Fatal("missing ack")
	}
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("model didn't start")
	}
	send(4, "session/prompt", Obj{"sessionId": id, "prompt": []Obj{{"type": "text", "text": "two"}}})
	send(5, "session/prompt", Obj{"sessionId": id, "prompt": []Obj{{"type": "text", "text": "one"}}, "idempotencyKey": "1"})
	if str(obj(reply(5).Result)["messageId"]) != mid {
		t.Fatal("idempotency mismatch")
	}
	close(release)
	if str(obj(reply(4).Result)["messageId"]) == "" {
		t.Fatal("queued prompt not inserted")
	}
	recv(func(r RPC) bool {
		u := obj(r.Params["update"])
		return u["sessionUpdate"] == "state_update" && u["state"] == "idle"
	})
	send(6, "session/close", Obj{"sessionId": id})
	if r := reply(6); r.Error != nil {
		t.Fatal(r.Error)
	}
	send(7, "session/resume", Obj{"sessionId": id, "cwd": a.dir, "replayFrom": Obj{"type": "start"}})
	found := false
	replay := false
	for {
		r := recv(func(RPC) bool { return true })
		u := obj(r.Params["update"])
		if u["sessionUpdate"] == "user_message" && u["messageId"] == mid {
			found = true
		}
		if u["sessionUpdate"] == "replay_complete" {
			replay = true
		}
		if string(r.ID) == "7" {
			if r.Error != nil || !found || !replay {
				t.Fatalf("bad replay %v %v %v", r, found, replay)
			}
			break
		}
	}
}
func TestACP2Client(t *testing.T) {
	a := appTest(t)
	cwd, _ := os.Getwd()
	c := a.config()
	c.Sandbox.TrustedPeers = true
	c.Agents = []Agent{{Name: "v2", Command: "python3", Args: []string{filepath.Join(cwd, "examples", "mock-acp2.py")}, ProtocolVersion: 2}}
	_ = a.saveConfig(c)
	s, _ := a.create(a.dir, "v2", "x", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e := a.run(ctx, s.ID, "hello"); e != nil {
		t.Fatal(e)
	}
	ss, _ := a.get(s.ID)
	if !strings.Contains(fmt.Sprint(ss.Events), "v2 completed") {
		t.Fatal("returned before idle")
	}
	a.peers[s.ID].close()
	<-a.peers[s.ID].done
}
func TestSQLiteMigrationIfEnabled(t *testing.T) {
	d := t.TempDir()
	s := &Session{ID: "id", Title: "legacy", Events: []Event{}, Messages: []Obj{}}
	if e := writeJSON(filepath.Join(d, "sessions.json"), map[string]*Session{"id": s}); e != nil {
		t.Fatal(e)
	}
	a, e := newApp(d, "sessions.json")
	if e != nil {
		t.Fatal(e)
	}
	if a.db.kind() != "sqlite" {
		t.Skip("requires -tags sqlite")
	}
	ss, e := a.get("id")
	if e != nil || ss.Title != "legacy" {
		t.Fatal(e)
	}
	a.emit("id", "assistant", "new", nil)
	b, e := newApp(d, "sessions.json")
	if e != nil {
		t.Fatal(e)
	}
	ss, e = b.get("id")
	if e != nil || len(ss.Events) != 1 {
		t.Fatal("migration repeated")
	}
	raw, e := os.ReadFile(filepath.Join(d, "sessions.sqlite3"))
	if e != nil || !bytes.HasPrefix(raw, []byte("SQLite format 3")) {
		t.Fatal("not a SQLite DB")
	}
}
