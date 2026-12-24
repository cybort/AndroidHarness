package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func appTest(t *testing.T) *App {
	t.Helper()
	a, e := newApp(t.TempDir(), "sessions.json")
	if e != nil {
		t.Fatal(e)
	}
	return a
}
func TestToolsAndMCP(t *testing.T) {
	a := appTest(t)
	c := a.config()
	c.Sandbox.TrustedNative = true
	c.Tools = []Tool{{Name: "test_echo", Command: "echo", Args: []string{"{{value}}"}, Schema: Obj{"type": "object", "properties": Obj{"value": Obj{"type": "string"}}, "required": []any{"value"}}, Enabled: true, AllowModel: false, Expose: false}}
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	if _, e := execTool(context.Background(), c, "test_echo", Obj{"value": "hello"}, a.dir, "model"); e == nil {
		t.Fatal("model bypass")
	}
	if _, e := execTool(context.Background(), c, "test_echo", Obj{"value": "hello"}, a.dir, "mcp"); e == nil {
		t.Fatal("mcp bypass")
	}
	if len(toolDefs(c, "mcp")) != 1 {
		t.Fatal("hidden tool listed")
	}
	c = a.config()
	c.Tools[0].Expose = true
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	v, e := a.mcp(context.Background(), RPC{Method: "tools/call", Params: Obj{"name": "test_echo", "arguments": Obj{"value": "hello"}}})
	if e != nil || obj(v)["isError"] != false {
		t.Fatalf("%v %v", v, e)
	}
	if _, e := execTool(context.Background(), c, "test_echo", Obj{"value": 2.0}, a.dir, "mcp"); e == nil {
		t.Fatal("bad arg accepted")
	}
}
func TestModelToolLoopAndPersistence(t *testing.T) {
	a := appTest(t)
	calls := 0
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var v Obj
		_ = json.NewDecoder(r.Body).Decode(&v)
		if calls == 1 {
			write(w, Obj{"choices": []Obj{{"message": Obj{"content": nil, "reasoning_content": "continuation", "tool_calls": []Obj{{"id": "call1", "type": "function", "function": Obj{"name": "platform_info", "arguments": "{}"}}}}}}})
		} else {
			ms := arr(v["messages"])
			if obj(ms[len(ms)-2])["reasoning_content"] != "continuation" {
				t.Error("lost tool continuation")
			}
			if str(obj(ms[len(ms)-1])["role"]) != "tool" {
				t.Error("missing tool response")
			}
			write(w, Obj{"choices": []Obj{{"message": Obj{"content": "done"}}}})
		}
	}))
	defer h.Close()
	c := a.config()
	c.Model = Model{h.URL, "mock", ""}
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	s, e := a.create(a.dir, "local", "test", nil)
	if e != nil {
		t.Fatal(e)
	}
	ctx, e := a.begin(s.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.begin(s.ID); e == nil {
		t.Fatal("parallel same session")
	}
	if e = a.run(ctx, s.ID, "hello"); e != nil {
		t.Fatal(e)
	}
	a.end(s.ID)
	b, e := newApp(a.dir, "sessions.json")
	if e != nil {
		t.Fatal(e)
	}
	ss, e := b.get(s.ID)
	if e != nil || len(ss.Events) != 4 || len(ss.Messages) != 4 || ss.Busy {
		t.Fatalf("bad persistence %+v %v", ss, e)
	}
	if _, ok := ss.Messages[1]["reasoning_content"]; ok {
		t.Fatal("persisted provider state")
	}
}
func TestSkills(t *testing.T) {
	a := appTest(t)
	root := a.config().SkillDirs[0]
	p := filepath.Join(root, "review")
	os.MkdirAll(p, 0700)
	os.WriteFile(filepath.Join(p, "SKILL.md"), []byte("---\nname: review\ndescription: Review changes\n---\nCheck risks."), 0600)
	if len(skills(a.config())) != 1 || !strings.Contains(skillText(a.config(), []string{"review"}), "Check risks") {
		t.Fatal("skill not loaded")
	}
	if skillText(a.config(), nil) != "" {
		t.Fatal("unselected skill loaded")
	}
}
func TestACPServerInitializeAndNew(t *testing.T) {
	a := appTest(t)
	var b bytes.Buffer
	fmt.Fprintln(&b, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{}}}`)
	raw, _ := json.Marshal(RPC{Version: "2.0", ID: json.RawMessage("2"), Method: "session/new", Params: Obj{"cwd": a.dir, "mcpServers": []Obj{}}})
	fmt.Fprintln(&b, string(raw))
	var out bytes.Buffer
	a.serveACP(&b, &out)
	var replies []RPC
	scan(&out, func(r RPC) { replies = append(replies, r) })
	if len(replies) != 2 || obj(replies[0].Result)["protocolVersion"] != float64(1) || str(obj(replies[1].Result)["sessionId"]) == "" {
		t.Fatalf("bad replies %+v", replies)
	}
}
func TestPermission(t *testing.T) {
	a := appTest(t)
	s, _ := a.create(a.dir, "local", "x", nil)
	out := make(chan Obj, 1)
	go func() { out <- a.permission(s.ID, Obj{"options": []any{Obj{"optionId": "yes"}}}) }()
	var p []Obj
	for i := 0; i < 100; i++ {
		p = a.permissionList()
		if len(p) > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if len(p) == 0 {
		t.Fatal("no pending")
	}
	id := str(p[0]["id"])
	if a.answerPermission(id, "bad") == nil {
		t.Fatal("invalid option")
	}
	if e := a.answerPermission(id, "yes"); e != nil {
		t.Fatal(e)
	}
	select {
	case v := <-out:
		if obj(v["outcome"])["optionId"] != "yes" {
			t.Fatal(v)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout")
	}
}

func TestACPClientSubprocess(t *testing.T) {
	a := appTest(t)
	p, e := filepath.Abs("examples/mock-acp.py")
	if e != nil {
		t.Fatal(e)
	}
	c := a.config()
	c.Sandbox.TrustedPeers = true
	c.Agents = []Agent{{Name: "fixture", Command: "python3", Args: []string{p}}}
	if e = a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	s, e := a.create(a.dir, "fixture", "test", nil)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e = a.run(ctx, s.ID, "hello"); e != nil {
		t.Fatal(e)
	}
	ss, e := a.get(s.ID)
	if e != nil || ss.RemoteID != "mock-session" || len(ss.Events) != 3 || ss.Events[2].Text != "hello" {
		t.Fatalf("bad ACP result %+v %v", ss, e)
	}
	a.peers[s.ID].close()
	<-a.peers[s.ID].done
	if e = a.run(ctx, s.ID, "resume"); e != nil {
		t.Fatal(e)
	}
	a.peers[s.ID].close()
	<-a.peers[s.ID].done
}

func TestSessionCreationPrecision(t *testing.T) {
	a := appTest(t)
	synctest.Test(t, func(t *testing.T) {
		for range 2 {
			time.Sleep(time.Nanosecond)
			s, err := a.create(a.dir, "local", "test", nil)
			if err != nil {
				t.Fatal(err)
			}
			if want := time.Now().Format(time.RFC3339Nano); s.Updated != want {
				t.Errorf("created at %s, want %s", s.Updated, want)
			}
		}
	})
}

func TestSessionListOrder(t *testing.T) {
	for _, tc := range []struct{ name, first, second, want string }{
		{"later update", "2026-01-01T12:00:00.1Z", "2026-01-01T12:00:00.2Z", "b"},
		{"UTC fork", "2026-01-01T12:00:00.5Z", "2026-01-01T12:00:00Z", "a"},
		{"offset", "2026-01-01T12:00:00Z", "2026-01-01T13:00:00+02:00", "a"},
		{"same instant", "2026-01-01T12:00:00Z", "2026-01-01T13:00:00+01:00", "a"},
		{"legacy tie", "2026-01-01T12:00:00Z", "2026-01-01T12:00:00Z", "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := Obj{"id": "a", "updated": tc.first}
			b := Obj{"id": "b", "updated": tc.second}
			for _, list := range [][]Obj{{a, b}, {b, a}} {
				sortSessionList(list)
				if list[0]["id"] != tc.want {
					t.Fatalf("got %v before %v", list[0], list[1])
				}
			}
		})
	}
}
