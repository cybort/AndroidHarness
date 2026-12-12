package collab

import "testing"

func TestWorkflowDAGAndBudget(t *testing.T) {
	d := definition()
	d.Workflows = []Workflow{{ID: "flow", Initiator: "lead", Nodes: []Node{{ID: "b", To: "worker", Prompt: "second", DependsOn: []string{"a"}}, {ID: "a", To: "worker", Prompt: "first"}}}}
	r, e := New(d)
	if e != nil {
		t.Fatal(e)
	}
	w, e := r.Plan("lead", "flow")
	if e != nil || w.Nodes[0].ID != "a" {
		t.Fatal(w, e)
	}
	if _, e = r.Plan("worker", "flow"); e == nil {
		t.Fatal("workflow exposed to wrong participant")
	}
	d.Workflows[0].Nodes[1].DependsOn = []string{"b"}
	if _, e = New(d); e == nil {
		t.Fatal("cycle accepted")
	}
	if _, e = r.WorkflowStart(Operation{Caller: "lead", WorkflowID: "flow", TaskID: "run"}); e != nil {
		t.Fatal(e)
	}
	if _, e = r.WorkflowStart(Operation{Caller: "lead", WorkflowID: "flow", TaskID: "run"}); e == nil {
		t.Fatal("duplicate workflow start")
	}
	if _, e = r.WorkflowFinish(Operation{Caller: "worker", TaskID: "run", RunState: "done"}); e == nil {
		t.Fatal("spoofed completion")
	}
	if _, e = r.WorkflowFinish(Operation{Caller: "lead", TaskID: "run", RunState: "done"}); e != nil {
		t.Fatal(e)
	}
}

func TestTemplateReplayAndLimit(t *testing.T) {
	d := definition()
	d.Links[2].Kinds = []Kind{Delegate}
	d.Links[2].ImmediatePrompt = true
	w := Workflow{ID: "loop", Initiator: "lead", Template: "review", Rounds: 2, Nodes: []Node{{ID: "draft", To: "worker", Prompt: "write"}, {ID: "check", To: "review", Prompt: "verify"}}}
	d.Workflows = []Workflow{w}
	path := t.TempDir() + "/journal.json"
	if _, e := CreateJournal(path, d); e != nil {
		t.Fatal(e)
	}
	j, e := OpenJournal(path)
	if e != nil {
		t.Fatal(e)
	}
	p, e := j.Plan("lead", "loop")
	if e != nil || len(p.Nodes) != 4 || p.Nodes[2].DependsOn[0] != "r1-check" {
		t.Fatal(p, e)
	}
	if _, e = j.Execute(Operation{Kind: "workflow_start", WorkflowID: "loop", TaskID: "x", Caller: "lead"}); e == nil {
		t.Fatal("expanded budget ignored")
	}
	for _, v := range []struct {
		name  string
		n     int
		valid bool
	}{{"pipeline", 1, true}, {"pipeline", 2, false}, {"round_robin", 8, true}, {"round_robin", 9, false}, {"review", -1, false}, {"other", 1, false}} {
		d.Workflows[0].Template = v.name
		d.Workflows[0].Rounds = v.n
		if _, e := New(d); (e == nil) != v.valid {
			t.Fatal(v, e)
		}
	}
	d.Workflows[0] = w
	d.Links[2].ImmediatePrompt = false
	if _, e = New(d); e == nil {
		t.Fatal("missing delegation permission")
	}
}
