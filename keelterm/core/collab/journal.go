package collab

import (
 "encoding/json"
 "errors"
 "fmt"
 "io"
 "os"
 "path/filepath"
 "sync"
)

const maxJournalBytes = 16 << 20
const maxTerminalResultBytes = 16384

func journalOperationLimit(d Definition) int {
	return d.MaxMessages*4 + d.MaxTasks*32 + 64
}

// Each dispatched consultation/workflow needs one more operation to finish.
// Hold its worst-case JSON bytes as well as its operation slot. A result can
// require up to six encoded bytes per input byte (e.g. an escaped NUL).
// Recalculate from replayed state so opening the journal cannot lose the hold.
func terminalBudget(r *Room) (slots, bytes int) {
	add := func(caller, kind, id string) {
		b, _ := json.Marshal(Operation{Caller: caller, Kind: kind, TaskID: id, RunState: "interrupted", Result: "x"})
		slots++
		// The placeholder "x" is replaced by the real encoded result and
		// appending the new event needs a comma.
		bytes += len(b) + 6*maxTerminalResultBytes
	}
	for id, run := range r.runs {
		if run.State == "reserved" {
			add(run.To, "complete", id)
		}
	}
	for id, run := range r.workflowRuns {
		if run.State == "reserved" {
			add(run.Initiator, "workflow_finish", id)
		}
	}
	return slots, bytes
}

// Operation is a host-authenticated intent. Journal replay uses precisely
// the same validators as live mutations. It never schedules a model turn.
type Operation struct {
 Caller string `json:"caller"`
 Kind string `json:"kind"`
 Message *Request `json:"message,omitempty"`
 Task *TaskSpec `json:"task,omitempty"`
 TaskID string `json:"taskId,omitempty"`
 Revision uint64 `json:"revision,omitempty"`
 Success bool `json:"success,omitempty"`
 Result string `json:"result,omitempty"`
 RunState string `json:"runState,omitempty"`
 At int64 `json:"at,omitempty"`
 WorkflowID string `json:"workflowId,omitempty"`
}
type JournalData struct {
 Definition Definition `json:"definition"`
 Operations []Operation `json:"operations"`
 Paused bool `json:"paused,omitempty"`
}
type Journal struct {
 mu sync.Mutex
 path string
 data JournalData
 room *Room
 closed bool
}
func deepCopy[T any](v T)(T,error){
 var out T
 b,e:=json.Marshal(v);if e!=nil{return out,e}
 e=json.Unmarshal(b,&out);return out,e
}
func replay(d JournalData)(*Room,error){
 r,e:=New(d.Definition);if e!=nil{return nil,e}
 if len(d.Operations)>journalOperationLimit(d.Definition){return nil,errors.New("journal operation limit exceeded")}
 for i,o:=range d.Operations{if _,e=apply(r,o);e!=nil{return nil,fmt.Errorf("journal operation %d: %w",i,e)}}
 return r,nil
}
func apply(r *Room,o Operation)(any,error){
 switch o.Kind{
 case "cancel_queued":
  if o.Message!=nil||o.Task!=nil||o.Revision!=0||o.Result!=""||o.RunState!=""||o.Success{return nil,errors.New("invalid cancellation")};return r.CancelQueued(o.Caller,o.TaskID)
 case "workflow_start":
  if o.Message!=nil||o.Task!=nil||o.Revision!=0||o.RunState!=""||o.Success||o.At!=0{return nil,errors.New("invalid workflow start")};return r.WorkflowStart(o)
 case "workflow_finish":
  if o.Message!=nil||o.Task!=nil||o.Revision!=0||o.WorkflowID!=""||o.Success||o.At!=0{return nil,errors.New("invalid workflow finish")};return r.WorkflowFinish(o)
 case "claim_lease","renew","finish_at","release","expire","cancel_task","requeue":
  if o.Message!=nil||o.Task!=nil||o.RunState!=""{return nil,errors.New("invalid task transition")};return r.LeaseAction(o)
 case "handoff_accept","handoff_reject":
  if o.Message!=nil||o.Task!=nil||o.RunState!=""||o.Result!=""||o.Success{return nil,errors.New("invalid handoff transition")};return r.HandoffAction(o)
 case "reserve":
  if o.Message!=nil||o.Task!=nil||o.Revision!=0||o.Result!=""||o.RunState!=""||o.Success{return nil,errors.New("invalid reservation")};return r.Reserve(o.Caller,o.TaskID)
 case "complete":
  if o.Message!=nil||o.Task!=nil||o.Revision!=0||o.Success{return nil,errors.New("invalid completion")};return r.Complete(o.Caller,o.TaskID,o.RunState,o.Result)
 case "send":
  if o.Message==nil||o.Task!=nil||o.TaskID!=""||o.Revision!=0||o.Success||o.Result!=""{return nil,errors.New("invalid send operation")}
  return r.Send(o.Caller,*o.Message)
 case "create":
  if o.Task==nil||o.Message!=nil||o.TaskID!=""||o.Revision!=0||o.Success||o.Result!=""{return nil,errors.New("invalid create operation")}
  return r.CreateTask(o.Caller,*o.Task)
 case "claim":
  if o.Message!=nil||o.Task!=nil||o.Success||o.Result!=""{return nil,errors.New("invalid claim operation")}
  return r.Claim(o.Caller,o.TaskID,o.Revision)
 case "finish":
  if o.Message!=nil||o.Task!=nil{return nil,errors.New("invalid finish operation")}
  return r.Finish(o.Caller,o.TaskID,o.Revision,o.Success,o.Result)
 default:return nil,errors.New("unknown journal operation")
 }
}
// A bounded, atomic snapshot of the journal. No multi-process writer support.
// Write failures leave the old in-memory state intact. A rename is the commit
// point; no external side effects occur as part of this transaction.
func saveJournal(path string,d JournalData)error{
 b,e:=json.Marshal(d);if e!=nil{return e}
 return saveJournalBytes(path,b)
}
func saveJournalBytes(path string,b []byte)error{
 if len(b)>maxJournalBytes{return errors.New("room storage budget exhausted")}
 f,e:=os.CreateTemp(filepath.Dir(path),".room-");if e!=nil{return e}
 defer os.Remove(f.Name())
 if _,e=f.Write(b);e==nil{e=f.Sync()}
 ce:=f.Close();if e!=nil{return e};if ce!=nil{return ce}
 return os.Rename(f.Name(),path)
}
func CreateJournal(path string,d Definition)(*Journal,error){
 if _,e:=os.Lstat(path);!errors.Is(e,os.ErrNotExist){if e!=nil{return nil,e};return nil,errors.New("room already exists")}
 copy,e:=deepCopy(d);if e!=nil{return nil,e}
 data:=JournalData{Definition:copy,Operations:[]Operation{}}
 r,e:=replay(data);if e!=nil{return nil,e}
 if e=saveJournal(path,data);e!=nil{return nil,e}
 return &Journal{path:path,data:data,room:r},nil
}
func OpenJournal(path string)(*Journal,error){
 f,e:=os.Open(path);if e!=nil{return nil,e};defer f.Close()
 b,e:=io.ReadAll(io.LimitReader(f,maxJournalBytes+1));if e!=nil{return nil,e}
 if len(b)>maxJournalBytes{return nil,errors.New("journal too large")}
 var d JournalData
 if e=json.Unmarshal(b,&d);e!=nil{return nil,e}
 r,e:=replay(d);if e!=nil{return nil,e}
 return &Journal{path:path,data:d,room:r},nil
}
func(j *Journal)Definition()Definition{
 j.mu.Lock();defer j.mu.Unlock()
 d,_:=deepCopy(j.data.Definition);return d
}
func(j *Journal)Execute(o Operation)(any,error){
 j.mu.Lock();defer j.mu.Unlock()
 if j.closed{return nil,errors.New("room closed")}
 // Replay into a new room first; commit state only after durable write.
 // Bounded O(n) per mutation is intentional for the small C1 preview.
 r,e:=replay(j.data);if e!=nil{return nil,e}
 o,e=deepCopy(o);if e!=nil{return nil,e}
 oldCount:=len(r.messages)
 v,e:=apply(r,o);if e!=nil{return nil,e}
 if o.Kind=="send"&&len(r.messages)==oldCount{return v,nil}
 terminal:=o.Kind=="complete"||o.Kind=="workflow_finish"
 if terminal {
  if len(o.Result)>maxTerminalResultBytes{return nil,errors.New("terminal result exceeds budget")}
  // Only fields consumed by terminal replay can spend the hold.
  o=Operation{Caller:o.Caller,Kind:o.Kind,TaskID:o.TaskID,RunState:o.RunState,Result:o.Result}
 }
 d:=JournalData{Definition:j.data.Definition,Paused:j.data.Paused,Operations:append(append([]Operation(nil),j.data.Operations...),o)}
 limit:=journalOperationLimit(d.Definition)
 if len(d.Operations)>limit{return nil,errors.New("journal operation limit exhausted")}
 b,e:=json.Marshal(d);if e!=nil{return nil,e}
 if !terminal {
  // Allow best-effort terminal writes from old journals that predate
  // holds. New admissions may not spend any outstanding terminal hold.
  holdSlots,holdBytes:=terminalBudget(r)
  if len(d.Operations)+holdSlots>limit{return nil,errors.New("journal operation limit exhausted")}
  // Include the optional pause field even when unset; toggling it later
  // must not be able to spend space held for a terminal result.
  pauseBytes:=0
  if !d.Paused{pauseBytes=len(`,"paused":true`)}
  if len(b)+holdBytes+pauseBytes>maxJournalBytes{return nil,errors.New("room storage budget exhausted")}
 }
 if e=saveJournalBytes(j.path,b);e!=nil{return nil,e}
 j.data=d;j.room=r;return v,nil
}
func(j *Journal)Inbox(caller string,after uint64,limit int)([]Envelope,error){
 j.mu.Lock();defer j.mu.Unlock()
 if j.closed{return nil,errors.New("room closed")}
 return j.room.Inbox(caller,after,limit)
}
func(j *Journal)Tasks(caller string)([]Task,error){
 j.mu.Lock();defer j.mu.Unlock()
 if j.closed{return nil,errors.New("room closed")}
 if !j.room.member(caller){return nil,errors.New("invalid participant")}
 out:=[]Task{}
 // Creation order is stable, no map iteration in the UI.
 for _,o:=range j.data.Operations{
  if o.Kind=="create"{t,e:=j.room.Task(caller,o.Task.ID);if e==nil{out=append(out,t)}}
 }
 return out,nil
}

func(j *Journal)Runs(caller string)([]RunRecord,error){
 j.mu.Lock();defer j.mu.Unlock();return j.room.Runs(caller)
}
func(j *Journal)MessageFor(caller,id string)(Envelope,error){
 j.mu.Lock();defer j.mu.Unlock();return j.room.MessageFor(caller,id)
}

func(j *Journal)Handoffs(caller string)([]HandoffRecord,error){
 j.mu.Lock();defer j.mu.Unlock();return j.room.Handoffs(caller)
}

func(j *Journal)Plan(caller,id string)(Workflow,error){
 j.mu.Lock();defer j.mu.Unlock();return j.room.Plan(caller,id)
}
func(j *Journal)WorkflowRuns(caller string)([]WorkflowRun,error){
 j.mu.Lock();defer j.mu.Unlock()
 out:=[]WorkflowRun{}
 for _,o:=range j.data.Operations{if o.Kind=="workflow_start"&&o.Caller==caller{out=append(out,j.room.workflowRuns[o.TaskID])}}
 if !j.room.member(caller){return nil,errors.New("invalid participant")}
 return out,nil
}

func(j *Journal)Paused()bool{
 j.mu.Lock();defer j.mu.Unlock();return j.data.Paused
}
func(j *Journal)SetPaused(paused bool)error{
 j.mu.Lock();defer j.mu.Unlock()
 if j.data.Paused==paused{return nil}
 d:=j.data;d.Paused=paused
 if e:=saveJournal(j.path,d);e!=nil{return e}
 j.data=d;return nil
}
