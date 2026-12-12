package collab

import (
 "os"
 "path/filepath"
 "testing"
)
func TestJournalRestartAndDuplicate(t *testing.T){
 p:=filepath.Join(t.TempDir(),"room.json")
 j,e:=CreateJournal(p,definition());if e!=nil{t.Fatal(e)}
 q:=Operation{Caller:"lead",Kind:"send",Message:&Request{ID:"m1",To:"worker",Kind:Prompt,Content:"test"}}
 if _,e=j.Execute(q);e!=nil{t.Fatal(e)}
 s:=Operation{Caller:"lead",Kind:"create",Task:&TaskSpec{ID:"a",Title:"build",Eligible:[]string{"worker"}}}
 if _,e=j.Execute(s);e!=nil{t.Fatal(e)}
 if _,e=j.Execute(Operation{Caller:"worker",Kind:"claim",TaskID:"a",Revision:1});e!=nil{t.Fatal(e)}
 j,e=OpenJournal(p);if e!=nil{t.Fatal(e)}
 if _,e=j.Execute(q);e!=nil{t.Fatal(e)}
 in,e:=j.Inbox("worker",0,10);if e!=nil||len(in)!=1{t.Fatal(in,e)}
 tasks,e:=j.Tasks("worker");if e!=nil||len(tasks)!=1||tasks[0].State!=Claimed{t.Fatal(tasks,e)}
 if _,e=j.Execute(Operation{Caller:"worker",Kind:"finish",TaskID:"a",Revision:2,Success:true});e!=nil{t.Fatal(e)}
 j,e=OpenJournal(p);if e!=nil{t.Fatal(e)}
 tasks,e=j.Tasks("worker");if e!=nil||tasks[0].State!=Done{t.Fatal(tasks,e)}
}
func TestJournalWriteFailureNoCommit(t *testing.T){
 dir:=t.TempDir();p:=filepath.Join(dir,"room.json")
 j,e:=CreateJournal(p,definition());if e!=nil{t.Fatal(e)}
 j.path=filepath.Join(dir,"missing","room.json")
 _,e=j.Execute(Operation{Caller:"lead",Kind:"send",Message:&Request{ID:"x",To:"worker",Kind:Message,Content:"test"}})
 if e==nil{t.Fatal("write unexpectedly succeeded")}
 in,e:=j.Inbox("worker",0,10);if e!=nil||len(in)!=0{t.Fatal(in,e)}
 j,e=OpenJournal(p);if e!=nil{t.Fatal(e)}
 in,e=j.Inbox("worker",0,10);if e!=nil||len(in)!=0{t.Fatal(in,e)}
}
func TestJournalRejectCorruption(t *testing.T){
 p:=filepath.Join(t.TempDir(),"room.json")
 if e:=os.WriteFile(p,[]byte("{"),0600);e!=nil{t.Fatal(e)}
 if _,e:=OpenJournal(p);e==nil{t.Fatal("corrupt journal accepted")}
}
