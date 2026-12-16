package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"keelterm/collab"
)

func TestCollaborationToolViewPagesLargeCollections(t *testing.T) {
	a, lead, worker, _ := collabFixture(t, "http://127.0.0.1:1")
	a.mu.Lock()
	base, err := a.openRoomLocked("room")
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	d := base.Definition()
	d.ID = "large-room"
	d.MaxMessages = 80
	d.MaxTasks = 16
	d.Links = append(d.Links, collab.Link{From: "worker", To: "lead", Kinds: []collab.Kind{collab.Message}})
	if err = a.createRoom(d); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	j, err := a.openRoomLocked(d.ID)
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	execute := func(op collab.Operation) {
		t.Helper()
		if _, e := j.Execute(op); e != nil {
			t.Fatalf("%s %s: %v", op.Kind, op.TaskID, e)
		}
	}
	expected := map[string]map[string]string{
		"runs": {}, "tasks": {}, "workflowRuns": {}, "inbox": {},
	}
	for i := 0; i < 9; i++ {
		id := fmt.Sprintf("run%d", i)
		res := strings.Repeat("r", 15<<10)
		if i == 0 {
			// The first record alone exceeds the aggregate share because of
			// JSON escaping, but it must fit intact in the dedicated view.
			res = strings.Repeat("\x00", 16<<10)
		}
		execute(collab.Operation{Caller: "lead", Kind: "send", Message: &collab.Request{ID: id, To: "worker", Kind: collab.Prompt, Delivery: collab.Immediate, Content: "consult"}})
		execute(collab.Operation{Caller: "lead", Kind: "reserve", TaskID: id})
		execute(collab.Operation{Caller: "worker", Kind: "complete", TaskID: id, RunState: "done", Result: res})
		expected["runs"][id] = res
		id = fmt.Sprintf("task%d", i)
		execute(collab.Operation{Caller: "lead", Kind: "create", Task: &collab.TaskSpec{ID: id, Title: "Task", Eligible: []string{"lead"}}})
		execute(collab.Operation{Caller: "lead", Kind: "claim", TaskID: id, Revision: 1})
		execute(collab.Operation{Caller: "lead", Kind: "finish", TaskID: id, Revision: 2, Success: true, Result: res})
		expected["tasks"][id] = res
		id = fmt.Sprintf("workflow%d", i)
		execute(collab.Operation{Caller: "lead", Kind: "workflow_start", TaskID: id, WorkflowID: "flow"})
		execute(collab.Operation{Caller: "lead", Kind: "workflow_finish", TaskID: id, RunState: "done", Result: res})
		expected["workflowRuns"][id] = res
	}
	for i := 0; i < 34; i++ {
		id := fmt.Sprintf("note%d", i)
		execute(collab.Operation{Caller: "worker", Kind: "send", Message: &collab.Request{ID: id, To: "lead", Kind: collab.Message, Delivery: collab.Queued, Content: "note"}})
		expected["inbox"][id] = "note"
	}
	type record struct {
		ID        string `json:"id"`
		MessageID string `json:"messageId"`
		Result    string `json:"result"`
		Content   string `json:"content"`
	}
	type response struct {
		Runs         []record                    `json:"runs"`
		Tasks        []record                    `json:"tasks"`
		WorkflowRuns []record                    `json:"workflowRuns"`
		Inbox        []record                    `json:"inbox"`
		Next         map[string]collabViewCursor `json:"next"`
	}
	read := func(op collabViewCursor) response {
		t.Helper()
		arg, e := json.Marshal(op)
		if e != nil {
			t.Fatal(e)
		}
		raw, e := a.collabTool(lead.ID, "model", Obj{"room": d.ID, "operation": string(arg)})
		if e != nil || len(raw) > collabToolOutputLimit {
			t.Fatalf("view %s: length=%d error=%v", arg, len(raw), e)
		}
		var v response
		if e = json.Unmarshal([]byte(raw), &v); e != nil {
			t.Fatal(e)
		}
		return v
	}
	first := read(collabViewCursor{Kind: "view"})
	for _, name := range []string{"runs", "tasks", "workflowRuns", "inbox"} {
		got := map[string]string{}
		for v, page := first, 0; ; page++ {
			if page > 20 {
				t.Fatal(name, "view did not make progress")
			}
			var rows []record
			switch name {
			case "runs":
				rows = v.Runs
			case "tasks":
				rows = v.Tasks
			case "workflowRuns":
				rows = v.WorkflowRuns
			case "inbox":
				rows = v.Inbox
			}
			for _, row := range rows {
				id, data := row.ID, row.Result
				if name == "runs" {
					id = row.MessageID
				} else if name == "inbox" {
					data = row.Content
				}
				if _, duplicate := got[id]; duplicate {
					t.Fatalf("duplicate %s record %s", name, id)
				}
				got[id] = data
			}
			if next, ok := v.Next[name]; ok {
				v = read(next)
			} else {
				break
			}
		}
		if len(got) != len(expected[name]) {
			t.Fatalf("%s count = %d, want %d", name, len(got), len(expected[name]))
		}
		for id, want := range expected[name] {
			if got[id] != want {
				t.Fatalf("%s %s result missing or truncated", name, id)
			}
		}
	}
	legacy := read(collabViewCursor{Kind: "view", Revision: 40})
	if len(legacy.Inbox) != 3 || legacy.Inbox[0].ID != "note31" {
		t.Fatalf("legacy inbox cursor changed: %#v", legacy.Inbox)
	}
	// Scoped MCP uses the same pagination contract, even with one result
	// that cannot fit in the aggregate view's share.
	scope, e := a.issueCollabScope(d.ID, lead.ID, "mcp", "", false)
	if e != nil {
		t.Fatal(e)
	}
	token := str(scope["token"])
	auth, e := a.authenticateCollabScope("mcp", token)
	if e != nil {
		t.Fatal(e)
	}
	result, e := a.collabMCP(auth, RPC{Method: "tools/call", Params: Obj{
		"name":      collabToolName,
		"arguments": Obj{"room": d.ID, "operation": `{"kind":"view","collection":"runs"}`},
	}})
	if e != nil {
		t.Fatal(e)
	}
	mcpOut := obj(result)
	mcpText := str(obj(mcpOut["content"].([]Obj)[0])["text"])
	var mcpPage response
	if mcpOut["isError"] != false || len(mcpText) > collabToolOutputLimit ||
		json.Unmarshal([]byte(mcpText), &mcpPage) != nil || len(mcpPage.Runs) == 0 ||
		mcpPage.Runs[0].Result != expected["runs"]["run0"] {
		t.Fatal("MCP dedicated page cannot retrieve original result")
	}
	if _, e := a.collabTool(worker.ID, "model", Obj{"room": d.ID, "operation": `{"kind":"view","collection":"runs"}`}); e == nil {
		t.Fatal("dedicated pages bypassed tool visibility")
	}
	for _, operation := range []string{
		`{"kind":"view","collection":"not-a-collection"}`,
		`{"kind":"view","collection":"tasks","after":"missing"}`,
		`{"kind":"view","collection":"inbox","after":"note1"}`,
		`{"kind":"cancel_run","taskId":"run0","collection":"runs"}`,
	} {
		if _, e := a.collabTool(lead.ID, "model", Obj{"room": d.ID, "operation": operation}); e == nil {
			t.Fatal("accepted invalid pagination:", operation)
		}
	}
}
