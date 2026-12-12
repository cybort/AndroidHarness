package collab

import "testing"

func TestWorkflowDAGAndBudget(t *testing.T){
 d:=definition()
 d.Workflows=[]Workflow{{ID:"flow",Initiator:"lead",Nodes:[]Node{{ID:"b",To:"worker",Prompt:"second",DependsOn:[]string{"a"}},{ID:"a",To:"worker",Prompt:"first"}}}}
 r,e:=New(d);if e!=nil{t.Fatal(e)}
 w,e:=r.Plan("lead","flow");if e!=nil||w.Nodes[0].ID!="a"{t.Fatal(w,e)}
 if _,e=r.Plan("worker","flow");e==nil{t.Fatal("workflow exposed to wrong participant")}
 d.Workflows[0].Nodes[1].DependsOn=[]string{"b"}
 if _,e=New(d);e==nil{t.Fatal("cycle accepted")}
 if _,e=r.WorkflowStart(Operation{Caller:"lead",WorkflowID:"flow",TaskID:"run"});e!=nil{t.Fatal(e)}
 if _,e=r.WorkflowStart(Operation{Caller:"lead",WorkflowID:"flow",TaskID:"run"});e==nil{t.Fatal("duplicate workflow start")}
 if _,e=r.WorkflowFinish(Operation{Caller:"worker",TaskID:"run",RunState:"done"});e==nil{t.Fatal("spoofed completion")}
 if _,e=r.WorkflowFinish(Operation{Caller:"lead",TaskID:"run",RunState:"done"});e!=nil{t.Fatal(e)}
}
