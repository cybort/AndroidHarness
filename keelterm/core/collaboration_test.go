package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"keelterm/collab"
)

func collabFixture(t *testing.T, modelURL string) (*App, *Session, *Session, *Session) {
	t.Helper()
	a := appTest(t)
	c := a.config()
	c.Model = Model{modelURL, "mock", ""}
	c.Workspaces = []Workspace{{ID: "project", Name: "Project", Root: t.TempDir()}}
	c.Identities = []Identity{{ID: "other", Name: "Other", Revision: 1}}
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	mk := func(title string) *Session {
		s, e := a.createProfile("", "local", title, nil, "default", "project", "")
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	lead, worker, review := mk("lead"), mk("worker"), mk("review")
	d := collab.Definition{Version: 1, ID: "room", WorkspaceID: "project", Participants: []collab.Participant{{ID: "lead", SessionID: lead.ID, CanCreateTask: true, AllowAgentTools: true, AllowMCP: true, AllowA2A: true}, {ID: "worker", SessionID: worker.ID}, {ID: "review", SessionID: review.ID}}, Links: []collab.Link{{From: "lead", To: "worker", Kinds: []collab.Kind{collab.Message, collab.Prompt, collab.Delegate}, ImmediatePrompt: true}, {From: "lead", To: "review", Kinds: []collab.Kind{collab.Delegate}, ImmediatePrompt: true}}, MaxMessages: 32, MaxTasks: 8, MaxPromptIntents: 16, Workflows: []collab.Workflow{{ID: "flow", Initiator: "lead", Nodes: []collab.Node{{ID: "first", To: "worker", Prompt: "first node"}, {ID: "second", To: "review", Prompt: "second node", DependsOn: []string{"first"}}}}}}
	d.Workflows = append(d.Workflows, collab.Workflow{ID: "passes", Initiator: "lead", Template: "review", Rounds: 2, Nodes: []collab.Node{{ID: "draft", To: "worker", Prompt: "plan"}, {ID: "check", To: "review", Prompt: "check"}}})
	if e := a.createRoom(d); e != nil {
		t.Fatal(e)
	}
	a.mu.Lock()
	a.origin = "http://127.0.0.1:8765"
	a.mu.Unlock()
	return a, lead, worker, review
}
func waitCollab(t *testing.T, a *App, lead *Session, predicate func(Obj) bool) Obj {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		v, e := a.roomView("room", lead.ID, 0)
		if e != nil {
			t.Fatal(e)
		}
		a.mu.Lock()
		idle := len(a.collabActive) == 0 && a.collabWorkflow == nil
		for _, s := range a.sessions {
			if s.Busy {
				idle = false
			}
		}
		a.mu.Unlock()
		if idle && predicate(v) {
			return v
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("collaboration did not settle")
	return nil
}
func TestCollaborationModelDispatchAndDAG(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p Obj
		if e := json.NewDecoder(r.Body).Decode(&p); e != nil {
			t.Error(e)
			w.WriteHeader(400)
			return
		}
		if len(arr(p["tools"])) != 0 {
			t.Error("delegated inference received tools")
		}
		ms := arr(p["messages"])
		if len(ms) != 2 {
			t.Error("unexpected context transfer")
		}
		prompt := str(obj(ms[len(ms)-1])["content"])
		if !strings.Contains(prompt, "Agent-origin") {
			t.Error("missing provenance")
		}
		n := calls.Add(1)
		if strings.Contains(prompt, "second node") && !strings.Contains(prompt, "result-2") {
			t.Errorf("dependency output missing: %s", prompt)
		}
		write(w, Obj{"choices": []Obj{{"message": Obj{"content": fmt.Sprintf("result-%d", n)}}}})
	}))
	defer server.Close()
	a, lead, worker, _ := collabFixture(t, server.URL)
	if !a.collabToolAvailable(lead.ID) || a.collabToolAvailable(worker.ID) {
		t.Fatal("tool exposure wrong")
	}
	if _, e := a.begin(worker.ID); e != nil {
		t.Fatal(e)
	}
	raw := `{"kind":"send","message":{"id":"m1","to":"worker","kind":"prompt","delivery":"immediate","content":"review"}}`
	if _, e := a.collabTool(lead.ID, "model", Obj{"room": "room", "operation": raw}); e != nil {
		t.Fatal(e)
	}
	if calls.Load() != 0 {
		t.Fatal("busy target invoked")
	}
	a.end(worker.ID)
	v := waitCollab(t, a, lead, func(v Obj) bool { return len(v["runs"].([]collab.RunRecord)) == 1 })
	if v["runs"].([]collab.RunRecord)[0].State != "done" || calls.Load() != 1 {
		t.Fatal(v, calls.Load())
	}
	if _, e := a.collabTool(lead.ID, "model", Obj{"room": "room", "operation": raw}); e != nil {
		t.Fatal(e)
	}
	if calls.Load() != 1 {
		t.Fatal("duplicate invoked")
	}
	if _, e := a.collabTool(lead.ID, "model", Obj{"room": "room", "operation": "{\"kind\":\"workflow\",\"workflowId\":\"flow\",\"taskId\":\"job\",\"result\":\"input\"}"}); e != nil {
		t.Fatal(e)
	}
	v = waitCollab(t, a, lead, func(v Obj) bool { return len(v["workflowRuns"].([]collab.WorkflowRun)) == 1 })
	if v["workflowRuns"].([]collab.WorkflowRun)[0].State != "done" || calls.Load() != 3 {
		t.Fatal(v, calls.Load())
	}
	s, e := a.get(worker.ID)
	if e != nil || len(s.Messages) != 0 {
		t.Fatal("agent request became human history", s, e)
	}
}
func TestCollaborationScopedProtocolAndPause(t *testing.T) {
	a, lead, worker, _ := collabFixture(t, "http://127.0.0.1:1")
	if _, e := a.collabTool(worker.ID, "model", Obj{"room": "room", "operation": "{\"kind\":\"view\"}"}); e == nil {
		t.Fatal("unauthorized model tool")
	}
	m, e := a.issueCollabScope("room", lead.ID, "mcp", "", false)
	if e != nil {
		t.Fatal(e)
	}
	token := str(m["token"])
	call := func(protocol, token, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://127.0.0.1:8765/collaboration/"+protocol, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		a.collaborationProtocolHTTP(w, r, "127.0.0.1:8765", "http://127.0.0.1:8765", protocol)
		return w
	}
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
	if w := call("mcp", token, list); w.Code != 200 || !strings.Contains(w.Body.String(), collabToolName) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("mcp", a.config().MCPToken, list); w.Code != 403 {
		t.Fatal("global MCP token bypass")
	}
	if w := call("mcp", token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"collab_orchestrate","arguments":{"room":"other","operation":"{\"kind\":\"view\"}"}}}`); !strings.Contains(w.Body.String(), "room outside scope") {
		t.Fatal(w.Body.String())
	}
	if e = a.revokeCollabScope(str(m["id"])); e != nil {
		t.Fatal(e)
	}
	if w := call("mcp", token, list); w.Code != 403 {
		t.Fatal("revocation failed")
	}
	x, e := a.issueCollabScope("room", lead.ID, "a2a", "worker", false)
	if e != nil {
		t.Fatal(e)
	}
	at := str(x["token"])
	send := `{"jsonrpc":"2.0","id":1,"method":"message/send","params":{"message":{"role":"user","messageId":"m","parts":[{"kind":"text","text":"test"}]}}}`
	if w := call("a2a", at, send); w.Code != 200 || !strings.Contains(w.Body.String(), "submitted") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("a2a", at, `{"jsonrpc":"2.0","id":2,"method":"tasks/cancel","params":{"id":"a2a-m"}}`); !strings.Contains(w.Body.String(), "canceled") {
		t.Fatal(w.Body.String())
	}
	if _, e = a.roomOperation("room", worker.ID, collab.Operation{Kind: "dispatch", TaskID: "a2a-m"}); e == nil {
		t.Fatal("cancelled task dispatched")
	}
	if e = a.setRoomPaused("room", true); e != nil {
		t.Fatal(e)
	}
	if w := call("a2a", at, send); w.Code != 403 {
		t.Fatal("paused room token accepted")
	}
	if _, e = a.roomView("room", lead.ID, 0); e == nil {
		t.Fatal("paused room visible")
	}
	if e = a.setRoomPaused("room", false); e != nil {
		t.Fatal(e)
	}
	if _, e = a.takeoverSession(lead.ID, "other"); e != nil {
		t.Fatal(e)
	}
	if a.collabToolAvailable(lead.ID) {
		t.Fatal("old room authority followed changed identity")
	}
}

func TestCollaborationTwoPassReview(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req Obj
		if e := json.NewDecoder(r.Body).Decode(&req); e != nil {
			t.Error(e)
			return
		}
		n := calls.Add(1)
		messages := arr(req["messages"])
		if len(messages) != 2 || len(arr(req["tools"])) != 0 {
			t.Error("unexpected context")
			return
		}
		prompt := str(obj(messages[1])["content"])
		if n > 1 && !strings.Contains(prompt, fmt.Sprintf("reply-%d", n-1)) {
			t.Error("lost prior review", prompt)
		}
		if n > 2 && strings.Contains(prompt, fmt.Sprintf("reply-%d", n-2)) {
			t.Error("unexpected history", prompt)
		}
		write(w, Obj{"choices": []Obj{{"message": Obj{"content": fmt.Sprintf("reply-%d", n)}}}})
	}))
	defer server.Close()
	a, lead, _, _ := collabFixture(t, server.URL)
	if _, e := a.collabTool(lead.ID, "model", Obj{"room": "room", "operation": `{"kind":"workflow","workflowId":"passes","taskId":"two","result":"scope"}`}); e != nil {
		t.Fatal(e)
	}
	v := waitCollab(t, a, lead, func(v Obj) bool { return len(v["workflowRuns"].([]collab.WorkflowRun)) == 1 })
	if v["workflowRuns"].([]collab.WorkflowRun)[0].State != "done" || calls.Load() != 4 {
		t.Fatal(v, calls.Load())
	}
}
