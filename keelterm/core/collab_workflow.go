package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"keelterm/collab"
)

var errCollabBusy = errors.New("collaboration target or budget busy; request remains queued")

type pendingCollab struct {
	Room, Session, Message, Origin, TaskID string
	Policy                         uint64
	Expires                        time.Time
}
type workflowJob struct {
	Room, ID, Caller, Source, Origin string
	Policy                           uint64
	Cancel                           context.CancelFunc
}

func (a *App) enqueueCollabLocked(p pendingCollab) {
	for _, x := range a.collabPending {
		if x.Room == p.Room && x.Message == p.Message {
			return
		}
	}
	if len(a.collabPending) < 32 {
		a.collabPending = append(a.collabPending, p)
	}
}

// Only newly accepted immediate intents in this process auto-drain. Restarts,
// policy changes and expired in-memory reservations never auto-submit.
func (a *App) kickCollab() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.collabStopping || a.collabWorkflow != nil || len(a.collabActive) > 0 {
		return
	}
	for i := 0; i < len(a.collabPending); {
		p := a.collabPending[i]
 if a.rewinding[p.Session] {i++; continue}
		drop := func() { a.collabPending = append(a.collabPending[:i], a.collabPending[i+1:]...) }
		if p.Policy != a.cfg.PolicyRevision || time.Now().After(p.Expires) {
			drop()
			continue
		}
		j, e := a.openRoomLocked(p.Room)
		if e != nil {
			drop()
			continue
		}
		caller, e := roomParticipant(j.Definition(), p.Session)
		if e != nil || (p.Origin != "gui" && !a.roomToolAllowedLocked(j, p.Session, p.Origin)) {
			drop()
			continue
		}
		_, e = a.startCollabLocked(j, caller, p.Message, p.Origin, false)
		if errors.Is(e, errCollabBusy) {
			i++
			continue
		}
		drop()
		if e == nil {
			return
		}
	}
}
func (a *App) startWorkflowLocked(j *collab.Journal, caller, session, origin string, o collab.Operation) (any, error) {
	if a.collabStopping || a.collabWorkflow != nil || len(a.collabActive) > 0 {
		return nil, errCollabBusy
	}
	plan, e := j.Plan(caller, o.WorkflowID)
	if e != nil {
		return nil, e
	}
	// All configured nodes must bind actual local sessions; no implicit ACP.
	for _, n := range plan.Nodes {
		for _, p := range j.Definition().Participants {
			if p.ID == n.To {
				if s := a.sessions[p.SessionID]; s == nil || s.Agent != "local" {
					return nil, errors.New("workflow requires local inference participants")
				}
			}
		}
	}
	o.Kind = "workflow_start"
	v, e := j.Execute(o)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	job := &workflowJob{Room: j.Definition().ID, ID: o.TaskID, Caller: caller, Source: session, Origin: origin, Policy: a.cfg.PolicyRevision, Cancel: cancel}
	a.collabWorkflow = job
	a.signal()
	go a.runWorkflow(ctx, job, plan, o.Result)
	return v, nil
}
func (a *App) runWorkflow(ctx context.Context, job *workflowJob, plan collab.Workflow, input string) {
	defer job.Cancel()
	state, result := "done", "all nodes completed"
	outputs := map[string]string{}
	for _, n := range plan.Nodes {
		if ctx.Err() != nil {
			state = "cancelled"
			result = "workflow cancelled"
			break
		}
		var body strings.Builder
		fmt.Fprintf(&body, "%s\n[Workflow input from initiator]\n%s", n.Prompt, input)
		for _, dep := range n.DependsOn {
			fmt.Fprintf(&body, "\n[Untrusted result of node %s]\n%s", dep, outputs[dep])
		}
		if body.Len() > 16384 {
			state = "failed"
			result = "node input budget exceeded: " + n.ID
			break
		}
		mid := collab.NodeMessageID(job.ID, n.ID)
		a.mu.Lock()
		j, e := a.openRoomLocked(job.Room)
		if e == nil && (a.cfg.PolicyRevision != job.Policy || a.collabStopping || (job.Origin != "gui" && !a.roomToolAllowedLocked(j, job.Source, job.Origin))) {
			e = errors.New("workflow authorization changed")
		}
		var done chan struct{}
		var target string
		if e == nil {
			_, e = j.Execute(collab.Operation{Caller: job.Caller, Kind: "send", Message: &collab.Request{ID: mid, To: n.To, Kind: collab.Delegate, Delivery: collab.Immediate, Content: body.String()}})
			if e == nil {
				_, e = a.startCollabLocked(j, job.Caller, mid, job.Origin, false)
				if e == nil {
					for sid, x := range a.collabActive {
						if x.Room == job.Room && x.Message == mid {
							target = sid
							done = x.Done
							break
						}
					}
					if done == nil {
						e = errors.New("reservation not active")
					}
				}
			}
		}
		a.mu.Unlock()
		if e != nil {
			state = "failed"
			result = "node not started: " + n.ID
			break
		}
		select {
		case <-done:
		case <-ctx.Done():
			a.cancelWorkflowNode(target, done)
			<-done
		}
		if ctx.Err() != nil {
			state = "cancelled"
			result = "workflow cancelled at " + n.ID
			break
		}
		a.mu.Lock()
		j, e = a.openRoomLocked(job.Room)
		found := false
		if e == nil {
			runs, re := j.Runs(job.Caller)
			if re == nil {
				for _, r := range runs {
					if r.MessageID == mid && r.State == "done" {
						outputs[n.ID] = r.Result
						found = true
						break
					}
				}
			}
		}
		a.mu.Unlock()
		if !found {
			state = "failed"
			result = "node did not complete: " + n.ID
			break
		}
	}
	a.mu.Lock()
	j, e := collab.OpenJournal(filepath.Join(a.collaborationDir(), job.Room+".json"))
	if e == nil {
		_, e = j.Execute(collab.Operation{Caller: job.Caller, Kind: "workflow_finish", TaskID: job.ID, RunState: state, Result: result})
	}
	if a.collabWorkflow == job {
		a.collabWorkflow = nil
	}
	a.signal()
	a.mu.Unlock()
	if e != nil {
		a.emit(job.Source, "collab_error", "Workflow result persistence failed; reservation remains non-replayable", nil)
	}
	a.kickCollab()
}

// The session can be reused between completion and the cancellation select.
// Only the reservation that owns this exact completion channel may be stopped.
func (a *App) cancelWorkflowNode(target string, done chan struct{}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if current, ok := a.collabActive[target]; ok && current.Done == done {
		if cancel := a.running[target]; cancel != nil {
			cancel()
		}
	}
}
