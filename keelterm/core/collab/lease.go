package collab

import "errors"

const maxLeaseSeconds int64=300
type HandoffRecord struct {
 MessageID string `json:"messageId"`
 TaskID string `json:"taskId"`
 From string `json:"from"`
 To string `json:"to"`
 Revision uint64 `json:"revision"`
 State string `json:"state"`
}
func validClock(now int64)bool{return now>0&&now<1<<40}
func activeLease(t Task,now int64)bool{return t.LeaseUntil==0||t.LeaseUntil>now}
// Task transitions are serialized with a revision CAS. The host supplies
// timestamps; replay uses the recorded time, not the current wall clock.
func(r *Room)LeaseAction(o Operation)(Task,error){
 r.mu.Lock();defer r.mu.Unlock()
 var zero Task
 t,ok:=r.tasks[o.TaskID]
 if !ok||!r.member(o.Caller)||!taskVisible(t,o.Caller)||t.Revision!=o.Revision||!validClock(o.At){return zero,errors.New("task unavailable or stale revision")}
 owner:=t.Owner==o.Caller
 live:=t.State==Claimed&&activeLease(t,o.At)
 switch o.Kind{
 case "claim_lease":
  if t.State!=Ready||!contains(t.Eligible,o.Caller){return zero,errors.New("claim rejected")}
  for _,d:=range t.DependsOn{if r.tasks[d].State!=Done{return zero,errors.New("dependency not completed")}}
  t.State=Claimed;t.Owner=o.Caller;t.LeaseUntil=o.At+maxLeaseSeconds
 case "renew":
  if !owner||!live||t.LeaseUntil==0{return zero,errors.New("lease not renewable")}
  t.LeaseUntil=o.At+maxLeaseSeconds
 case "finish_at":
  if !owner||!live||len(o.Result)>16384{return zero,errors.New("finish rejected or lease expired")}
  t.State=Failed;if o.Success{t.State=Done};t.Result=o.Result;t.LeaseUntil=0
 case "release":
  if !owner||!live{return zero,errors.New("release rejected")}
  // Voluntary release is not proof of no side effects; no automatic execution.
  t.State=Ready;t.Owner="";t.LeaseUntil=0
 case "expire":
  if t.State!=Claimed||t.LeaseUntil==0||t.LeaseUntil>o.At{return zero,errors.New("lease not expired")}
  t.State=Interrupted;t.LeaseUntil=0
 case "cancel_task":
  if (!owner&&t.CreatedBy!=o.Caller)||(t.State!=Ready&&t.State!=Claimed){return zero,errors.New("cancel rejected")}
  t.State=Cancelled;t.LeaseUntil=0
 case "requeue":
  if t.CreatedBy!=o.Caller||(t.State!=Interrupted&&t.State!=Cancelled&&t.State!=Failed){return zero,errors.New("requeue rejected")}
  t.State=Ready;t.Owner="";t.LeaseUntil=0;t.Result=""
 default:return zero,errors.New("unknown task transition")
 }
 t.Revision++;r.tasks[t.ID]=t;return copyTask(t),nil
}
func(r *Room)HandoffAction(o Operation)(HandoffRecord,error){
 r.mu.Lock();defer r.mu.Unlock()
 h,ok:=r.handoffs[o.TaskID]
 if !ok||h.To!=o.Caller||h.State!="offered"||h.Revision!=o.Revision||!validClock(o.At){return HandoffRecord{},errors.New("handoff unavailable or stale")}
 if o.Kind=="handoff_reject"{h.State="rejected";r.handoffs[h.MessageID]=h;return h,nil}
 if o.Kind!="handoff_accept"{return HandoffRecord{},errors.New("invalid handoff action")}
 t,ok:=r.tasks[h.TaskID]
 if !ok||t.State!=Claimed||t.Owner!=h.From||t.Revision!=h.Revision||!activeLease(t,o.At)||!contains(t.Eligible,h.To){return HandoffRecord{},errors.New("handoff offer no longer valid")}
 t.Owner=h.To;t.Revision++;t.LeaseUntil=o.At+maxLeaseSeconds;r.tasks[t.ID]=t
 h.State="accepted";r.handoffs[h.MessageID]=h;return h,nil
}
func(r *Room)Handoffs(caller string)([]HandoffRecord,error){
 r.mu.Lock();defer r.mu.Unlock()
 if !r.member(caller){return nil,errors.New("invalid participant")}
 out:=[]HandoffRecord{}
 for _,m:=range r.messages{if h,ok:=r.handoffs[m.ID];ok&&(h.From==caller||h.To==caller){out=append(out,h)}}
 return out,nil
}
