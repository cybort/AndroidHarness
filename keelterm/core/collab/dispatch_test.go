package collab

import (
 "path/filepath"
 "testing"
)
func TestDispatchDurableAndScoped(t *testing.T){
 p:=filepath.Join(t.TempDir(),"room.json")
 j,e:=CreateJournal(p,definition());if e!=nil{t.Fatal(e)}
 q:=Operation{Caller:"lead",Kind:"send",Message:&Request{ID:"p",To:"worker",Kind:Prompt,Content:"test"}}
 if _,e=j.Execute(q);e!=nil{t.Fatal(e)}
 for _,caller:=range []string{"lead","review"}{if _,e=j.Execute(Operation{Caller:caller,Kind:"reserve",TaskID:"p"});e==nil{t.Fatal("unapproved reservation")}}
 if _,e=j.Execute(Operation{Caller:"worker",Kind:"reserve",TaskID:"p"});e!=nil{t.Fatal(e)}
 j,e=OpenJournal(p);if e!=nil{t.Fatal(e)}
 if _,e=j.Execute(Operation{Caller:"worker",Kind:"reserve",TaskID:"p"});e==nil{t.Fatal("duplicate execution")}
 if _,e=j.Execute(Operation{Caller:"lead",Kind:"complete",TaskID:"p",RunState:"done"});e==nil{t.Fatal("spoofed result")}
 if _,e=j.Execute(Operation{Caller:"worker",Kind:"complete",TaskID:"p",RunState:"done",Result:"ok"});e!=nil{t.Fatal(e)}
 j,e=OpenJournal(p);if e!=nil{t.Fatal(e)}
 runs,e:=j.Runs("lead");if e!=nil||len(runs)!=1||runs[0].Result!="ok"{t.Fatal(runs,e)}
 runs,e=j.Runs("review");if e!=nil||len(runs)!=0{t.Fatal(runs,e)}
}
func TestDelegateBudget(t *testing.T){
 r:=room(t)
 for _,id:=range []string{"a","b"}{if _,e:=r.Send("lead",Request{ID:id,To:"worker",Kind:Delegate,Delivery:Immediate,Content:"test"});e!=nil{t.Fatal(e)}}
 if _,e:=r.Send("lead",Request{ID:"c",To:"worker",Kind:Prompt,Content:"test"});e==nil{t.Fatal("delegate bypassed budget")}
}
