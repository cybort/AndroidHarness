package collab

import (
 "sync"
 "testing"
)
func definition()Definition{return Definition{Version:1,ID:"room",WorkspaceID:"project",Participants:[]Participant{
 {ID:"lead",SessionID:"s1",CanCreateTask:true},{ID:"worker",SessionID:"s2"},{ID:"review",SessionID:"s3"},
 },Links:[]Link{{From:"lead",To:"worker",Kinds:[]Kind{Message,Prompt,Delegate,Handoff},ImmediatePrompt:true},{From:"worker",To:"lead",Kinds:[]Kind{Message,Artifact}},{From:"lead",To:"review",Kinds:[]Kind{Prompt}}},MaxMessages:8,MaxTasks:8,MaxPromptIntents:2}}
func room(t *testing.T)*Room{t.Helper();r,e:=New(definition());if e!=nil{t.Fatal(e)};return r}
func TestRoutesAndNoImplicitTrigger(t *testing.T){
 r:=room(t)
 q:=Request{ID:"m1",To:"worker",Kind:Message,Content:"note"}
 v,e:=r.Send("lead",q);if e!=nil||v.Delivery!=Queued{t.Fatal(v,e)}
 v2,e:=r.Send("lead",q);if e!=nil||v!=v2{t.Fatal(v2,e)}
 q.Content="changed";if _,e=r.Send("lead",q);e==nil{t.Fatal("conflicting replay")}
 q.ID="m2";q.Delivery=Immediate;if _,e=r.Send("lead",q);e==nil{t.Fatal("message must not trigger")}
 if _,e=r.Send("worker",Request{ID:"x",To:"review",Kind:Prompt,Content:"bypass"});e==nil{t.Fatal("unconfigured route")}
 in,e:=r.Inbox("worker",0,10);if e!=nil||len(in)!=1{t.Fatal(in,e)}
 in,e=r.Inbox("review",0,10);if e!=nil||len(in)!=0{t.Fatal(in,e)}
}
func TestPromptBudget(t *testing.T){
 r:=room(t)
 q:=Request{ID:"p1",To:"review",Kind:Prompt,Delivery:Immediate,Content:"review"}
 if _,e:=r.Send("lead",q);e==nil{t.Fatal("immediate without opt-in")}
 q.To="worker";if _,e:=r.Send("lead",q);e!=nil{t.Fatal(e)}
 if _,e:=r.Send("lead",q);e!=nil{t.Fatal(e)}
 q.ID="p2";if _,e:=r.Send("lead",q);e!=nil{t.Fatal(e)}
 q.ID="p3";if _,e:=r.Send("lead",q);e==nil{t.Fatal("budget exceeded")}
}
func TestTaskCASAndDependencies(t *testing.T){
 r:=room(t)
 a,e:=r.CreateTask("lead",TaskSpec{ID:"a",Title:"build",Eligible:[]string{"worker","review"}});if e!=nil{t.Fatal(e)}
 b,e:=r.CreateTask("lead",TaskSpec{ID:"b",Title:"test",DependsOn:[]string{"a"},Eligible:[]string{"review"}});if e!=nil{t.Fatal(e)}
 if _,e=r.Claim("review","b",b.Revision);e==nil{t.Fatal("dependency bypass")}
 var wg sync.WaitGroup;winners:=make(chan Task,2)
 for _,p:=range []string{"worker","review"}{wg.Add(1);go func(p string){defer wg.Done();if v,e:=r.Claim(p,"a",a.Revision);e==nil{winners<-v}}(p)}
 wg.Wait();close(winners);if len(winners)!=1{t.Fatal("double claim")}
 w:=<-winners
 if _,e=r.Finish("lead","a",w.Revision,true,"fake");e==nil{t.Fatal("non-owner completed")}
 if _,e=r.Finish(w.Owner,"a",a.Revision,true,"stale");e==nil{t.Fatal("stale revision accepted")}
 if _,e=r.Finish(w.Owner,"a",w.Revision,true,"ok");e!=nil{t.Fatal(e)}
 if _,e=r.Claim("review","b",b.Revision);e!=nil{t.Fatal(e)}
}
func TestDefinitionAndTaskIsolation(t *testing.T){
 d:=definition();r,e:=New(d);if e!=nil{t.Fatal(e)}
 d.Links[0].Kinds[0]=Artifact
 if _,e=r.Send("lead",Request{ID:"x",To:"worker",Kind:Artifact,Content:"mutated"});e==nil{t.Fatal("caller mutated route")}
 a,e:=r.CreateTask("lead",TaskSpec{ID:"a",Title:"private",Eligible:[]string{"worker"}});if e!=nil{t.Fatal(e)}
 a.Eligible[0]="review"
 if _,e=r.Task("review","a");e==nil{t.Fatal("private task visible")}
 if _,e=r.Claim("review","a",1);e==nil{t.Fatal("mutated eligibility")}
 if _,e=r.CreateTask("worker",TaskSpec{ID:"b",Title:"bad",Eligible:[]string{"worker"}});e==nil{t.Fatal("unauthorized creator")}
 d=definition();d.Participants[1].SessionID=d.Participants[0].SessionID;if _,e=New(d);e==nil{t.Fatal("duplicate session")}
}
