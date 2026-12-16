package collab

import "testing"

func TestLeaseHandoffFencing(t *testing.T){
 r:=room(t)
 // Extend configured route for the worker -> review handoff.
 r.links[[2]string{"worker","review"}]=Link{From:"worker",To:"review",Kinds:[]Kind{Handoff}}
 _,e:=r.CreateTask("lead",TaskSpec{ID:"t",Title:"work",Eligible:[]string{"worker","review"}});if e!=nil{t.Fatal(e)}
 a,e:=r.LeaseAction(Operation{Caller:"worker",Kind:"claim_lease",TaskID:"t",Revision:1,At:100});if e!=nil||a.LeaseUntil!=400{t.Fatal(a,e)}
 _,e=r.Send("worker",Request{ID:"offer",To:"review",Kind:Handoff,TaskID:"t",TaskRevision:a.Revision,Content:"take over"});if e!=nil{t.Fatal(e)}
 _,e=r.HandoffAction(Operation{Caller:"lead",Kind:"handoff_accept",TaskID:"offer",Revision:a.Revision,At:110});if e==nil{t.Fatal("wrong recipient")}
 h,e:=r.HandoffAction(Operation{Caller:"review",Kind:"handoff_accept",TaskID:"offer",Revision:a.Revision,At:110});if e!=nil||h.State!="accepted"{t.Fatal(h,e)}
 if _,e=r.LeaseAction(Operation{Caller:"worker",Kind:"finish_at",TaskID:"t",Revision:a.Revision,At:120,Success:true});e==nil{t.Fatal("old owner not fenced")}
 if _,e=r.LeaseAction(Operation{Caller:"review",Kind:"finish_at",TaskID:"t",Revision:3,At:410,Success:true});e==nil{t.Fatal("expired lease finished")}
 z,e:=r.LeaseAction(Operation{Caller:"lead",Kind:"expire",TaskID:"t",Revision:3,At:410});if e!=nil||z.State!=Interrupted{t.Fatal(z,e)}
 if _,e=r.LeaseAction(Operation{Caller:"review",Kind:"claim_lease",TaskID:"t",Revision:z.Revision,At:411});e==nil{t.Fatal("automatic replay")}
 z,e=r.LeaseAction(Operation{Caller:"lead",Kind:"requeue",TaskID:"t",Revision:z.Revision,At:411});if e!=nil||z.State!=Ready{t.Fatal(z,e)}
}
