package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestACP2RunsBuiltinWithoutInboundMCP(t *testing.T) {
	a := appTest(t)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p Obj
		_ = json.NewDecoder(r.Body).Decode(&p)
		ms := arr(p["messages"])
		if len(ms) > 0 && obj(ms[len(ms)-1])["role"] == "tool" {
			write(w, Obj{"choices": []Obj{{"message": Obj{"content": "tool succeeded"}}}})
			return
		}
		write(w, Obj{"choices": []Obj{{"message": Obj{"tool_calls": []Obj{{"id": "fixture", "type": "function", "function": Obj{"name": "platform_info", "arguments": "{}"}}}}}}})
	}))
	defer h.Close()
	cfg := a.config()
	cfg.Model = Model{h.URL, "mock", ""}
	if e := a.saveConfig(cfg); e != nil {
		t.Fatal(e)
	}
	w := newRewindWire(t, a)
	w.send(t, 1, "initialize", Obj{"protocolVersion": 2})
	w.until(t, 1)
	w.send(t, 2, "session/new", Obj{"cwd": a.dir, "mcpServers": []Obj{}})
	r, _ := w.until(t, 2)
	sid := str(obj(r.Result)["sessionId"])
	w.send(t, 3, "session/prompt", Obj{"sessionId": sid, "prompt": []Obj{{"type": "text", "text": "platform?"}}})
	r, _ = w.until(t, 3)
	if r.Error != nil {
		t.Fatal(r.Error)
	}
	w.idle(t)
	s, e := a.get(sid)
	if e != nil || len(s.Messages) != 4 || s.Messages[2]["role"] != "tool" || s.Messages[3]["content"] != "tool succeeded" {
		t.Fatal(s, e)
	}
}

func TestACP2CancelPreservesEarlierCompletedTool(t *testing.T) {
	a := appTest(t)
	entered := make(chan struct{}, 1)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q RPC
		_ = json.NewDecoder(r.Body).Decode(&q)
		result := Obj{}
		switch q.Method {
		case "server/discover":
			_ = json.NewEncoder(w).Encode(RPC{Version: "2.0", ID: q.ID, Error: &RPCError{-32601, "not supported"}})
			return
		case "initialize":
			result = Obj{"protocolVersion": "2025-11-25", "capabilities": Obj{"tools": Obj{}}}
		case "tools/list":
			result = Obj{"tools": []Obj{{"name": "echo", "inputSchema": Obj{"type": "object"}}}}
		case "tools/call":
			entered <- struct{}{}
			<-r.Context().Done()
			return
		}
		_ = json.NewEncoder(w).Encode(RPC{Version: "2.0", ID: q.ID, Result: result})
	}))
	defer peer.Close()
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		write(w, Obj{"choices": []Obj{{"message": Obj{"tool_calls": []Obj{
			{"id": "done", "type": "function", "function": Obj{"name": "platform_info", "arguments": "{}"}},
			{"id": "cancel", "type": "function", "function": Obj{"name": "mcp_fixture_echo", "arguments": "{}"}},
		}}}}})
	}))
	defer h.Close()
	cfg := a.config()
	cfg.Model = Model{h.URL, "mock", ""}
	cfg.Sandbox.AllowRemoteMCP = true
	cfg.MCPServers = []MCPConfig{{Name: "fixture", Transport: "http", URL: peer.URL, Enabled: true, AllowModel: true, Tools: []string{"echo"}}}
	if e := a.saveConfig(cfg); e != nil {
		t.Fatal(e)
	}
	w := newRewindWire(t, a)
	w.send(t, 1, "initialize", Obj{"protocolVersion": 2})
	w.until(t, 1)
	w.send(t, 2, "session/new", Obj{"cwd": a.dir})
	r, _ := w.until(t, 2)
	sid := str(obj(r.Result)["sessionId"])
	w.send(t, 3, "session/prompt", Obj{"sessionId": sid, "prompt": []Obj{{"type": "text", "text": "two tools"}}})
	r, _ = w.until(t, 3)
	if r.Error != nil {
		t.Fatal(r.Error)
	}
	select {
	case <-entered:
	case <-time.After(4 * time.Second):
		t.Fatal("second tool did not start")
	}
	w.send(t, 4, "session/cancel", Obj{"sessionId": sid})
	if r, _ = w.until(t, 4); r.Error != nil {
		t.Fatal(r.Error)
	}
	w.idle(t)
	s, e := a.get(sid)
	if e != nil || len(s.Messages) != 3 || len(arr(s.Messages[1]["tool_calls"])) != 1 || s.Messages[2]["tool_call_id"] != "done" {
		t.Fatal(s, e)
	}
}
