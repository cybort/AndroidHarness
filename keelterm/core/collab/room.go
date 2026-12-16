// Package collab provides a bounded, opt-in, transport-neutral coordination
// kernel. It is not a dispatcher, sandbox, permission issuer or model runtime.
// Only trusted host code may construct participants or supply a caller identity.
package collab

import (
 "errors"
 "fmt"
 "reflect"
 "regexp"
 "sync"
)

type Kind string
const (
 Message Kind = "message"
 Prompt Kind = "prompt"
 Delegate Kind = "delegate"
 Handoff Kind = "handoff"
 Artifact Kind = "artifact"
)
type Delivery string
const (
 Queued Delivery = "queued"
 Immediate Delivery = "immediate"
)
type Participant struct {
 ID string `json:"id"`
 SessionID string `json:"sessionId"`
 IdentityID string `json:"identityId,omitempty"`
 IdentityRevision int `json:"identityRevision,omitempty"`
 CanCreateTask bool `json:"canCreateTask,omitempty"`
 AllowAgentTools bool `json:"allowAgentTools,omitempty"`
 AllowMCP bool `json:"allowMcp,omitempty"`
 AllowA2A bool `json:"allowA2a,omitempty"`
}
type Link struct {
 From string `json:"from"`
 To string `json:"to"`
 Kinds []Kind `json:"kinds"`
 ImmediatePrompt bool `json:"immediatePrompt,omitempty"`
}
type Definition struct {
 Version int `json:"version"`
 ID string `json:"id"`
 WorkspaceID string `json:"workspaceId"`
 Participants []Participant `json:"participants"`
 Links []Link `json:"links"`
 MaxMessages int `json:"maxMessages"`
 MaxTasks int `json:"maxTasks"`
 MaxPromptIntents int `json:"maxPromptIntents"`
 Workflows []Workflow `json:"workflows,omitempty"`
}
type Request struct {
 ID string `json:"id"`
 To string `json:"to"`
 Kind Kind `json:"kind"`
 Delivery Delivery `json:"delivery"`
 Content string `json:"content"`
 TaskID string `json:"taskId,omitempty"`
 TaskRevision uint64 `json:"taskRevision,omitempty"`
 ReplyTo string `json:"replyTo,omitempty"`
}
type Envelope struct {
 Request
 From string `json:"from"`
 Sequence uint64 `json:"sequence"`
}
type TaskState string
const (
 Ready TaskState = "ready"
 Claimed TaskState = "claimed"
 Done TaskState = "done"
 Failed TaskState = "failed"
 Interrupted TaskState = "interrupted"
 Cancelled TaskState = "cancelled"
)
type TaskSpec struct {
 ID string `json:"id"`
 Title string `json:"title"`
 DependsOn []string `json:"dependsOn,omitempty"`
 Eligible []string `json:"eligible"`
}
type Task struct {
 TaskSpec
 CreatedBy string `json:"createdBy"`
 Owner string `json:"owner,omitempty"`
 State TaskState `json:"state"`
 Revision uint64 `json:"revision"`
 Result string `json:"result,omitempty"`
 LeaseUntil int64 `json:"leaseUntil,omitempty"`
}
type Room struct {
 mu sync.Mutex
 definition Definition
 members map[string]Participant
 links map[[2]string]Link
 messages []Envelope
 byID map[string]Envelope
 tasks map[string]Task
 runs map[string]RunRecord
 handoffs map[string]HandoffRecord
 workflows map[string]Workflow
 workflowRuns map[string]WorkflowRun
 promptIntents int
 sequence uint64
}
var idPattern=regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$")
func validID(s string)bool{return idPattern.MatchString(s)}
func validKind(k Kind)bool{
 switch k {case Message,Prompt,Delegate,Handoff,Artifact:return true};return false
}
func copyTask(t Task)Task{
 t.DependsOn=append([]string(nil),t.DependsOn...)
 t.Eligible=append([]string(nil),t.Eligible...)
 return t
}
// New checks finite explicit topology. Session membership and live workspace
// identity must be verified by the host against the actual session store.
func New(d Definition)(*Room,error){
 if d.Version!=1||!validID(d.ID)||!validID(d.WorkspaceID){return nil,errors.New("invalid room definition")}
 if len(d.Participants)<1||len(d.Participants)>32||len(d.Links)>992||
 d.MaxMessages<1||d.MaxMessages>4096||d.MaxTasks<1||d.MaxTasks>512||
 d.MaxPromptIntents<0||d.MaxPromptIntents>d.MaxMessages{return nil,errors.New("invalid collaboration limits")}
 r:=&Room{definition:d,members:map[string]Participant{},links:map[[2]string]Link{},byID:map[string]Envelope{},tasks:map[string]Task{},runs:map[string]RunRecord{},handoffs:map[string]HandoffRecord{},workflows:map[string]Workflow{},workflowRuns:map[string]WorkflowRun{}}
 seenSessions:=map[string]bool{}
 for _,p:=range d.Participants{
  if !validID(p.ID)||!validID(p.SessionID)||seenSessions[p.SessionID]{return nil,errors.New("invalid or duplicate participant session")}
  if _,ok:=r.members[p.ID];ok{return nil,errors.New("duplicate participant")}
  r.members[p.ID]=p;seenSessions[p.SessionID]=true
 }
 for _,e:=range d.Links{
  key:=[2]string{e.From,e.To}
  if e.From==e.To||!r.member(e.From)||!r.member(e.To)||len(e.Kinds)==0||len(e.Kinds)>5{return nil,errors.New("invalid link")}
  if _,ok:=r.links[key];ok{return nil,errors.New("duplicate link")}
  seen:=map[Kind]bool{}
  for _,k:=range e.Kinds{if !validKind(k)||seen[k]{return nil,errors.New("invalid or duplicate kind")};seen[k]=true}
  if e.ImmediatePrompt&&!seen[Prompt]&&!seen[Delegate]{return nil,errors.New("immediate requires prompt link")}
  e.Kinds=append([]Kind(nil),e.Kinds...);r.links[key]=e
 }
 if len(d.Workflows)>16{return nil,errors.New("too many workflows")}
 for _,w:=range d.Workflows{if _,ok:=r.workflows[w.ID];ok{return nil,errors.New("duplicate workflow")};plan,e:=r.validateWorkflow(w);if e!=nil{return nil,e};r.workflows[w.ID]=plan}
 return r,nil
}
func(r *Room)member(id string)bool{_,ok:=r.members[id];return ok}
func contains(xs []string,s string)bool{for _,x:=range xs{if x==s{return true}};return false}
func allows(e Link,k Kind)bool{for _,x:=range e.Kinds{if x==k{return true}};return false}
func taskVisible(t Task,actor string)bool{return t.CreatedBy==actor||t.Owner==actor||contains(t.Eligible,actor)}
// Send records a routing intent, not execution or actual delivery. Caller is
// the authenticated participant supplied by trusted host code, never a body
// field from a model. An identical ID is idempotent; conflicting reuse fails.
func(r *Room)Send(caller string,q Request)(Envelope,error){
 r.mu.Lock();defer r.mu.Unlock()
 var zero Envelope
 if !r.member(caller)||!validID(q.ID)||!validID(q.To)||!validKind(q.Kind)||len(q.Content)==0||len(q.Content)>16384{return zero,errors.New("invalid message")}
 e,ok:=r.links[[2]string{caller,q.To}]
 if !ok||!allows(e,q.Kind){return zero,errors.New("route not allowed")}
 if q.Delivery==""{q.Delivery=Queued}
 if q.Delivery!=Queued&&(q.Delivery!=Immediate||!isInvocation(q.Kind)||!e.ImmediatePrompt){return zero,errors.New("delivery not allowed")}
 if old,ok:=r.byID[q.ID];ok{
  if old.From==caller&&reflect.DeepEqual(old.Request,q){return old,nil}
  return zero,errors.New("conflicting message ID")
 }
 if q.Kind==Handoff&&q.TaskRevision!=0{
  t,ok:=r.tasks[q.TaskID];if !ok||t.State!=Claimed||t.Owner!=caller||t.Revision!=q.TaskRevision||!contains(t.Eligible,q.To){return zero,errors.New("invalid or stale handoff offer")}
 }
 if q.TaskID!=""{
  t,ok:=r.tasks[q.TaskID];if !ok||!taskVisible(t,caller)||!taskVisible(t,q.To){return zero,errors.New("task not visible to both participants")}
 }
 if q.ReplyTo!=""{
  p,ok:=r.byID[q.ReplyTo];if !ok||p.From!=q.To||p.To!=caller{return zero,errors.New("invalid reply reference")}
 }
 if len(r.messages)>=r.definition.MaxMessages{return zero,errors.New("room message budget exhausted")}
 if isInvocation(q.Kind)&&r.promptIntents>=r.definition.MaxPromptIntents{return zero,errors.New("prompt intent budget exhausted")}
 r.sequence++
 v:=Envelope{Request:q,From:caller,Sequence:r.sequence}
 r.messages=append(r.messages,v);r.byID[q.ID]=v
 if q.Kind==Handoff&&q.TaskRevision!=0{r.handoffs[q.ID]=HandoffRecord{MessageID:q.ID,TaskID:q.TaskID,From:caller,To:q.To,Revision:q.TaskRevision,State:"offered"}}
 if isInvocation(q.Kind){r.promptIntents++}
 return v,nil
}
// Inbox returns bounded records intended for this participant; it never
// inserts them into a model prompt or claims delivery acknowledgement.
func(r *Room)Inbox(caller string,after uint64,limit int)([]Envelope,error){
 r.mu.Lock();defer r.mu.Unlock()
 if !r.member(caller)||limit<1||limit>128{return nil,errors.New("invalid inbox request")}
 out:=[]Envelope{}
 for _,m:=range r.messages{if m.To==caller&&m.Sequence>after{out=append(out,m);if len(out)==limit{break}}}
 return out,nil
}
// CreateTask only permits dependencies on existing tasks (therefore no
// dependency cycles). A dependency becomes satisfied only by Done.
func(r *Room)CreateTask(caller string,s TaskSpec)(Task,error){
 r.mu.Lock();defer r.mu.Unlock()
 var zero Task
 p,ok:=r.members[caller]
 if !ok||!p.CanCreateTask||!validID(s.ID)||len(s.Title)==0||len(s.Title)>1024||len(s.DependsOn)>32||len(s.Eligible)<1||len(s.Eligible)>32{return zero,errors.New("invalid task or creator")}
 if _,ok:=r.tasks[s.ID];ok{return zero,errors.New("task already exists")}
 if len(r.tasks)>=r.definition.MaxTasks{return zero,errors.New("task budget exhausted")}
 seen:=map[string]bool{}
 for _,x:=range s.Eligible{if !r.member(x)||seen[x]{return zero,errors.New("invalid task eligibility")};seen[x]=true}
 seen=map[string]bool{}
 for _,x:=range s.DependsOn{t,ok:=r.tasks[x];if !ok||!taskVisible(t,caller)||seen[x]{return zero,errors.New("invalid dependency")};seen[x]=true}
 t:=copyTask(Task{TaskSpec:s,CreatedBy:caller,State:Ready,Revision:1})
 r.tasks[t.ID]=t;return copyTask(t),nil
}
func(r *Room)Claim(caller,id string,revision uint64)(Task,error){
 r.mu.Lock();defer r.mu.Unlock()
 t,ok:=r.tasks[id]
 if !ok||!r.member(caller)||!contains(t.Eligible,caller)||t.Revision!=revision||t.State!=Ready{return Task{},errors.New("claim rejected or stale revision")}
 for _,d:=range t.DependsOn{if r.tasks[d].State!=Done{return Task{},errors.New("dependency not completed")}}
 t.Owner=caller;t.State=Claimed;t.Revision++;r.tasks[id]=t;return copyTask(t),nil
}
func(r *Room)Finish(caller,id string,revision uint64,success bool,result string)(Task,error){
 r.mu.Lock();defer r.mu.Unlock()
 t,ok:=r.tasks[id]
 if !ok||!r.member(caller)||t.Owner!=caller||t.Revision!=revision||t.State!=Claimed||t.LeaseUntil!=0||len(result)>16384{return Task{},errors.New("finish rejected or stale revision")}
 t.State=Failed;if success{t.State=Done};t.Result=result;t.Revision++;r.tasks[id]=t;return copyTask(t),nil
}
func(r *Room)Task(caller,id string)(Task,error){
 r.mu.Lock();defer r.mu.Unlock()
 t,ok:=r.tasks[id];if !ok||!r.member(caller)||!taskVisible(t,caller){return Task{},fmt.Errorf("task unavailable")};return copyTask(t),nil
}
