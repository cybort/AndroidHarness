package collab

import "errors"

type RunRecord struct {
 MessageID string `json:"messageId"`
 From string `json:"from"`
 To string `json:"to"`
 State string `json:"state"`
 Result string `json:"result,omitempty"`
}
func isInvocation(k Kind)bool{return k==Prompt||k==Delegate}
func(r *Room)Reserve(caller,id string)(RunRecord,error){
 r.mu.Lock();defer r.mu.Unlock()
 m,ok:=r.byID[id]
 if !ok||!isInvocation(m.Kind)||(caller!=m.To&&(caller!=m.From||m.Delivery!=Immediate)){return RunRecord{},errors.New("dispatch not allowed")}
 if _,ok=r.runs[id];ok{return RunRecord{},errors.New("already dispatched; never automatically replay")}
 v:=RunRecord{MessageID:id,From:m.From,To:m.To,State:"reserved"};r.runs[id]=v;return v,nil
}
func(r *Room)Complete(caller,id,state,result string)(RunRecord,error){
 r.mu.Lock();defer r.mu.Unlock()
 v,ok:=r.runs[id]
 if !ok||v.To!=caller||v.State!="reserved"||len(result)>16384{return RunRecord{},errors.New("invalid completion")}
 if state!="done"&&state!="failed"&&state!="cancelled"&&state!="interrupted"{return RunRecord{},errors.New("invalid terminal state")}
 v.State=state;v.Result=result;r.runs[id]=v;return v,nil
}
func(r *Room)Runs(caller string)([]RunRecord,error){
 r.mu.Lock();defer r.mu.Unlock()
 if !r.member(caller){return nil,errors.New("invalid participant")}
 out:=[]RunRecord{}
 for _,m:=range r.messages{if v,ok:=r.runs[m.ID];ok&&(v.From==caller||v.To==caller){out=append(out,v)}}
 return out,nil
}
func(r *Room)MessageFor(caller,id string)(Envelope,error){
 r.mu.Lock();defer r.mu.Unlock()
 m,ok:=r.byID[id];if !ok||(m.From!=caller&&m.To!=caller){return Envelope{},errors.New("message unavailable")}
 return m,nil
}

func(r *Room)CancelQueued(caller,id string)(RunRecord,error){
 r.mu.Lock();defer r.mu.Unlock()
 m,ok:=r.byID[id];if !ok||!isInvocation(m.Kind)||(m.From!=caller&&m.To!=caller){return RunRecord{},errors.New("queued request unavailable")}
 if v,ok:=r.runs[id];ok{if v.State=="cancelled"{return v,nil};return RunRecord{},errors.New("request already reserved or completed")}
 v:=RunRecord{MessageID:id,From:m.From,To:m.To,State:"cancelled",Result:"cancelled before dispatch"};r.runs[id]=v;return v,nil
}
