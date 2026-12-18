package main

import (
 "errors"
 "os"
 "path/filepath"
 "regexp"
 "sort"
 "strings"
 "time"
 "keelterm/collab"
)

var roomIDPattern=regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$")

// Room mutations run under a.mu. Operator, model and protocol principals
// have distinct authority. No remote tool grant is inferred from membership.
func(a *App) collaborationDir()string{return filepath.Join(a.dir,"collaboration",filepath.Base(a.store))}
func(a *App) validateRoomLocked(d collab.Definition)error{
 if _,e:=collab.New(d);e!=nil{return e}
 var workspace *Workspace
 for i:=range a.cfg.Workspaces{if a.cfg.Workspaces[i].ID==d.WorkspaceID{workspace=&a.cfg.Workspaces[i];break}}
 if workspace==nil{return errors.New("room requires a registered workspace")}
 root,e:=filepath.EvalSymlinks(workspace.Root);if e!=nil{return e}
 for _,p:=range d.Participants{
  s:=a.sessions[p.SessionID];if s==nil{return errors.New("unknown participant session")}
  ws,id:=workspaceIdentity(s)
  if p.IdentityID!=""{rev:=1;if s.Profile!=nil{rev=s.Profile.Identity.Revision};if p.IdentityID!=id||p.IdentityRevision!=rev{return errors.New("participant identity snapshot changed; create a new room")}}
  if ws!=d.WorkspaceID||s.Cwd!=root{return errors.New("participant workspace mismatch")}
  if id!="default"{found:=false;for _,i:=range a.cfg.Identities{if i.ID==id{found=true;break}};if !found{return errors.New("participant identity revoked")}}
 }
 return nil
}
func(a *App) openRoomLocked(id string)(*collab.Journal,error){
 if !roomIDPattern.MatchString(id){return nil,errors.New("invalid room ID")}
 j,e:=collab.OpenJournal(filepath.Join(a.collaborationDir(),id+".json"));if e!=nil{return nil,e}
 d:=j.Definition();if d.ID!=id{return nil,errors.New("room identity mismatch")}
 if j.Paused(){return nil,errors.New("room paused")}
 if e=a.validateRoomLocked(d);e!=nil{return nil,e};return j,nil
}
func(a *App) createRoom(d collab.Definition)error{
 a.mu.Lock();defer a.mu.Unlock()
 for i:=range d.Participants{p:=&d.Participants[i];s:=a.sessions[p.SessionID];if s==nil{return errors.New("unknown participant session")};_,p.IdentityID=workspaceIdentity(s);p.IdentityRevision=1;if s.Profile!=nil{p.IdentityRevision=s.Profile.Identity.Revision}}
 if e:=a.validateRoomLocked(d);e!=nil{return e}
 dir:=a.collaborationDir();if e:=os.MkdirAll(dir,0700);e!=nil{return e}
 entries,e:=os.ReadDir(dir);if e!=nil{return e}
 if liveRoomCount(entries)>=32{return errors.New("room limit exhausted")}
 if _,e=os.Lstat(a.archivedRoomPath(d.ID));e==nil{return errors.New("room ID is archived; use a new ID")}else if !errors.Is(e,os.ErrNotExist){return e}
 _,e=collab.CreateJournal(filepath.Join(dir,d.ID+".json"),d)
 if e==nil{a.signal()};return e
}
func(a *App) roomList()([]Obj,error){
 a.mu.Lock();defer a.mu.Unlock()
 entries,e:=os.ReadDir(a.collaborationDir());if errors.Is(e,os.ErrNotExist){return []Obj{},nil};if e!=nil{return nil,e}
 if liveRoomCount(entries)>32{return nil,errors.New("room directory limit exceeded")}
 out:=[]Obj{}
 for _,f:=range entries{
  if !liveRoomFile(f){continue}
  id:=strings.TrimSuffix(f.Name(),".json")
  j,e:=a.openRoomLocked(id)
  if e!=nil{out=append(out,Obj{"id":id,"available":false,"error":e.Error()});continue}
  out=append(out,Obj{"id":id,"available":true,"definition":j.Definition()})
 }
 sort.Slice(out,func(i,j int)bool{return str(out[i]["id"])<str(out[j]["id"])})
 return out,nil
}
func(a *App) roomView(id,sessionID string,after uint64)(Obj,error){
 a.mu.Lock();defer a.mu.Unlock()
 j,e:=a.openRoomLocked(id);if e!=nil{return nil,e}
 p,e:=roomParticipant(j.Definition(),sessionID);if e!=nil{return nil,e}
 in,e:=j.Inbox(p,after,128);if e!=nil{return nil,e}
 tasks,e:=j.Tasks(p);if e!=nil{return nil,e}
 runs,e:=j.Runs(p);if e!=nil{return nil,e};a.annotateRunsLocked(id,runs)
 handoffs,e:=j.Handoffs(p);if e!=nil{return nil,e}
 workflows,e:=j.WorkflowRuns(p);if e!=nil{return nil,e};a.annotateWorkflowsLocked(id,workflows)
 return Obj{"participant":p,"definition":j.Definition(),"inbox":in,"tasks":tasks,"runs":runs,"handoffs":handoffs,"workflowRuns":workflows},nil
}
func roomParticipant(d collab.Definition,sessionID string)(string,error){
 for _,p:=range d.Participants{if p.SessionID==sessionID{return p.ID,nil}}
 return "",errors.New("session is not a room participant")
}
func(a *App) roomOperation(id,sessionID string,o collab.Operation)(any,error){
 return a.roomOperationOrigin(id,sessionID,o,"gui")
}
func(a *App) roomOperationOrigin(id,sessionID string,o collab.Operation,origin string)(any,error){
 a.mu.Lock();defer a.mu.Unlock()
 if a.rewinding[sessionID] && (origin!="gui" || o.Kind=="dispatch" || o.Kind=="dispatch_acp" || o.Kind=="workflow" || o.Kind=="send"){return nil,errors.New("session rewind in progress")}
 j,e:=a.openRoomLocked(id);if e!=nil{return nil,e}
 d:=j.Definition()
 p,e:=roomParticipant(d,sessionID);if e!=nil{return nil,e}
 if origin!="gui"{
  if !a.roomToolAllowedLocked(j,sessionID,origin){return nil,errors.New("collaboration tool not authorized")}
 }
 if o.Caller!=""{return nil,errors.New("caller is derived from session")}
 o.Caller=p
 if o.At!=0||o.RunState!=""{return nil,errors.New("host-owned operation fields")}
 switch o.Kind{
 case "workflow":return a.startWorkflowLocked(j,p,sessionID,origin,o)
 case "cancel_workflow":
  if w:=a.collabWorkflow;w!=nil&&w.Room==id&&w.ID==o.TaskID&&w.Caller==p{w.Cancel();return Obj{"state":"cancelling"},nil};return nil,errors.New("no active authorized workflow")
 case "dispatch","dispatch_acp":
  if origin!="gui"{return nil,errors.New("queued dispatch requires operator confirmation")};if a.collabWorkflow!=nil{return nil,errCollabBusy}
  return a.startCollabLocked(j,p,o.TaskID,origin,o.Kind=="dispatch_acp")
 case "cancel_run":
  m,e:=j.MessageFor(p,o.TaskID);if e!=nil{return nil,e}
  for sid,v:=range a.collabActive{if v.Room==id&&v.Message==m.ID{if cancel:=a.running[sid];cancel!=nil{cancel()};return Obj{"state":"cancelling"},nil}}
  v,e:=j.Execute(collab.Operation{Caller:p,Kind:"cancel_queued",TaskID:o.TaskID});if e==nil{for i:=0;i<len(a.collabPending);{q:=a.collabPending[i];if q.Room==id&&q.Message==o.TaskID{a.collabPending=append(a.collabPending[:i],a.collabPending[i+1:]...)}else{i++}};a.signal()};return v,e
 case "claim":o.Kind="claim_lease";o.At=time.Now().Unix()
 case "finish":o.Kind="finish_at";o.At=time.Now().Unix()
 case "renew","release","expire","cancel_task","handoff_accept","handoff_reject":o.At=time.Now().Unix()
 case "requeue":if origin!="gui"{return nil,errors.New("requeue requires operator review of previous side effects")};o.At=time.Now().Unix()
 case "send":if o.Message!=nil&&o.Message.Kind==collab.Handoff&&(o.Message.TaskID==""||o.Message.TaskRevision==0){return nil,errors.New("handoff requires claimed task and revision")}
 case "create":
 default:return nil,errors.New("unsupported collaboration operation")
 }
 // Membership and the idempotency lookup are protected by the host lock.
 // Execute still validates the entire payload, including conflicting ID reuse.
 duplicate := false
 if o.Kind=="send"&&o.Message!=nil{_,seen:=j.MessageFor(p,o.Message.ID);duplicate=seen==nil}
 v,e:=j.Execute(o);if e!=nil{return nil,e};a.signal()
 // The operation ID of an accepted handoff identifies the offer, not the task.
 switch result:=v.(type){
 case collab.Task:a.wakeTaskLocked(id,result.ID)
 case collab.HandoffRecord:if result.State=="accepted"{a.wakeTaskLocked(id,result.TaskID)}
 }
 if o.Kind=="cancel_task"{
  a.dropPendingCollabLocked(func(q pendingCollab)bool{return q.Room==id&&q.TaskID==o.TaskID})
  for sid,job:=range a.collabActive{if job.Room==id&&job.TaskID==o.TaskID{if cancel:=a.running[sid];cancel!=nil{cancel()}}}
 }
 if o.Kind=="send"&&o.Message!=nil&&o.Message.Delivery==collab.Immediate{
  if duplicate{return Obj{"message":v,"dispatch":"duplicate"},nil}
  // Recording precedes reservation. A busy target or a duplicate delivery
  // remains in the mailbox; do not silently overwrite or replay a run.
  var run collab.RunRecord
  if a.collabWorkflow!=nil{e=errCollabBusy}else{run,e=a.startCollabLocked(j,p,o.Message.ID,origin,false)}
  if errors.Is(e,errCollabBusy){a.enqueueCollabLocked(pendingCollab{Room:id,Session:sessionID,Message:o.Message.ID,TaskID:o.Message.TaskID,Origin:origin,Policy:a.cfg.PolicyRevision,Expires:time.Now().Add(5*time.Minute)})}
  if e!=nil{return Obj{"message":v,"dispatch":"queued_or_already_reserved","reason":e.Error()},nil}
  return Obj{"message":v,"run":run},nil
 }
 return v,nil
}

func(a *App) annotateRunsLocked(room string,runs []collab.RunRecord){
 for i:=range runs{if runs[i].State=="reserved"{active:=false;for _,job:=range a.collabActive{if job.Room==room&&job.Message==runs[i].MessageID{active=true;break}};if !active{runs[i].State="interrupted";runs[i].Result="reservation has no active process; no automatic replay"}}}
}
func(a *App) annotateWorkflowsLocked(room string,runs []collab.WorkflowRun){
 for i:=range runs{if runs[i].State=="reserved"&&(a.collabWorkflow==nil||a.collabWorkflow.Room!=room||a.collabWorkflow.ID!=runs[i].ID){runs[i].State="interrupted";runs[i].Result="workflow reservation has no active process; no automatic replay"}}
}
func(a *App) setRoomPaused(id string,paused bool)error{
 a.mu.Lock();defer a.mu.Unlock()
 if !roomIDPattern.MatchString(id){return errors.New("invalid room ID")}
 j,e:=collab.OpenJournal(filepath.Join(a.collaborationDir(),id+".json"));if e!=nil{return e}
 d:=j.Definition();if d.ID!=id{return errors.New("room identity mismatch")}
 if !paused{if e=a.validateRoomLocked(d);e!=nil{return e}}
 if e=j.SetPaused(paused);e!=nil{return e}
 if paused{
  if run:=a.scheduleActive;run!=nil&&run.job.Spec.Probe!=nil&&run.job.Spec.Probe.Room==id{run.cancel()}
  for i:=0;i<len(a.collabPending);{if a.collabPending[i].Room==id{a.collabPending=append(a.collabPending[:i],a.collabPending[i+1:]...)}else{i++}}
  for sid,job:=range a.collabActive{if job.Room==id{if cancel:=a.running[sid];cancel!=nil{cancel()}}}
  if w:=a.collabWorkflow;w!=nil&&w.Room==id{w.Cancel()}
  for key,scope:=range a.collabScopes{if scope.Room==id{delete(a.collabScopes,key)}}
 }
 a.signal();return nil
}
