package collab

import (
	"errors"
	"fmt"
)

type Node struct {
	ID        string   `json:"id"`
	To        string   `json:"to"`
	Prompt    string   `json:"prompt"`
	DependsOn []string `json:"dependsOn,omitempty"`
}
type Workflow struct {
	Template  string `json:"template,omitempty"`
	Rounds    int    `json:"rounds,omitempty"`
	ID        string `json:"id"`
	Initiator string `json:"initiator"`
	Nodes     []Node `json:"nodes"`
}
type WorkflowRun struct {
	ID         string `json:"id"`
	WorkflowID string `json:"workflowId"`
	Initiator  string `json:"initiator"`
	State      string `json:"state"`
	Result     string `json:"result,omitempty"`
}

func (r *Room) validateWorkflow(w Workflow) (Workflow, error) {
	if w.Template != "" || w.Rounds != 0 {
		var err error
		w, err = expandTemplate(w)
		if err != nil {
			return Workflow{}, err
		}
	}
	if !validID(w.ID) || !r.member(w.Initiator) || len(w.Nodes) < 1 || len(w.Nodes) > 16 {
		return Workflow{}, errors.New("invalid workflow")
	}
	ids := map[string]bool{}
	for _, n := range w.Nodes {
		e, ok := r.links[[2]string{w.Initiator, n.To}]
		if !validID(n.ID) || len(n.ID) > 48 || ids[n.ID] || len(n.Prompt) == 0 || len(n.Prompt) > 4096 || len(n.DependsOn) > 8 || !ok || !allows(e, Delegate) || !e.ImmediatePrompt {
			return Workflow{}, errors.New("invalid node or delegation route")
		}
		ids[n.ID] = true
	}
	for _, n := range w.Nodes {
		seen := map[string]bool{}
		for _, dep := range n.DependsOn {
			if !ids[dep] || dep == n.ID || seen[dep] {
				return Workflow{}, errors.New("invalid dependency")
			}
			seen[dep] = true
		}
	}
	out := Workflow{ID: w.ID, Initiator: w.Initiator}
	done := map[string]bool{}
	// Stable topological order; no arbitrary scripts or unbounded cycles.
	for len(out.Nodes) < len(w.Nodes) {
		progress := false
		for _, n := range w.Nodes {
			if done[n.ID] {
				continue
			}
			ready := true
			for _, d := range n.DependsOn {
				if !done[d] {
					ready = false
					break
				}
			}
			if !ready {
				continue
			}
			n.DependsOn = append([]string(nil), n.DependsOn...)
			out.Nodes = append(out.Nodes, n)
			done[n.ID] = true
			progress = true
		}
		if !progress {
			return Workflow{}, errors.New("workflow dependency cycle")
		}
	}
	return out, nil
}
func (r *Room) Plan(caller, id string) (Workflow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.workflows[id]
	if !ok || w.Initiator != caller {
		return Workflow{}, errors.New("workflow not authorized")
	}
	out := w
	out.Nodes = append([]Node(nil), w.Nodes...)
	for i := range out.Nodes {
		out.Nodes[i].DependsOn = append([]string(nil), out.Nodes[i].DependsOn...)
	}
	return out, nil
}
func (r *Room) WorkflowStart(o Operation) (WorkflowRun, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.workflows[o.WorkflowID]
	if !ok || w.Initiator != o.Caller || !validID(o.TaskID) || len(o.TaskID) > 64 || len(o.Result) > 4096 {
		return WorkflowRun{}, errors.New("workflow not authorized or invalid input")
	}
	if _, ok = r.workflowRuns[o.TaskID]; ok {
		return WorkflowRun{}, errors.New("workflow already recorded; no automatic replay")
	}
	if len(r.workflowRuns) >= 32 || r.promptIntents+len(w.Nodes) > r.definition.MaxPromptIntents || len(r.messages)+len(w.Nodes) > r.definition.MaxMessages {
		return WorkflowRun{}, errors.New("workflow budget exhausted")
	}
	for _, n := range w.Nodes {
		if _, ok := r.byID[NodeMessageID(o.TaskID, n.ID)]; ok {
			return WorkflowRun{}, errors.New("workflow message collision")
		}
	}
	v := WorkflowRun{ID: o.TaskID, WorkflowID: o.WorkflowID, Initiator: o.Caller, State: "reserved"}
	r.workflowRuns[v.ID] = v
	return v, nil
}
func (r *Room) WorkflowFinish(o Operation) (WorkflowRun, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.workflowRuns[o.TaskID]
	if !ok || v.Initiator != o.Caller || v.State != "reserved" || len(o.Result) > 16384 {
		return WorkflowRun{}, errors.New("invalid workflow completion")
	}
	if o.RunState != "done" && o.RunState != "failed" && o.RunState != "cancelled" && o.RunState != "interrupted" {
		return WorkflowRun{}, errors.New("invalid workflow state")
	}
	v.State = o.RunState
	v.Result = o.Result
	r.workflowRuns[v.ID] = v
	return v, nil
}
func (r *Room) WorkflowRuns(caller string) ([]WorkflowRun, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.member(caller) {
		return nil, errors.New("invalid participant")
	}
	out := []WorkflowRun{}
	for _, v := range r.workflowRuns {
		if v.Initiator == caller {
			out = append(out, v)
		}
	}
	return out, nil
}
func NodeMessageID(run, node string) string { return fmt.Sprintf("wf-%s-%s", run, node) }

// Compile operator-defined templates before the ordinary route and budget checks.
// Only the preceding result is forwarded. No model selects a route or loop count.
func expandTemplate(w Workflow) (Workflow, error) {
	bad := errors.New("invalid workflow template, rounds or steps")
	count := len(w.Nodes)
	if count < 1 || count > 16 {
		return Workflow{}, bad
	}
	rounds := w.Rounds
	if rounds == 0 {
		rounds = 1
	}
	if rounds < 1 || rounds > 16/count {
		return Workflow{}, bad
	}
	switch w.Template {
	case "pipeline":
		if rounds != 1 {
			return Workflow{}, bad
		}
	case "review":
		if count != 2 || w.Nodes[0].To == w.Nodes[1].To {
			return Workflow{}, bad
		}
	case "round_robin":
		if count < 2 {
			return Workflow{}, bad
		}
	default:
		return Workflow{}, bad
	}
	seen := map[string]bool{}
	for _, n := range w.Nodes {
		if !validID(n.ID) || seen[n.ID] || len(n.DependsOn) > 0 {
			return Workflow{}, bad
		}
		seen[n.ID] = true
	}
	out := Workflow{ID: w.ID, Initiator: w.Initiator}
	prev := ""
	for i := 1; i <= rounds; i++ {
		for _, n := range w.Nodes {
			if rounds > 1 {
				n.ID = fmt.Sprintf("r%d-%s", i, n.ID)
			}
			if prev != "" {
				n.DependsOn = []string{prev}
			}
			out.Nodes = append(out.Nodes, n)
			prev = n.ID
		}
	}
	return out, nil
}
