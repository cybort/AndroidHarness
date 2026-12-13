package collab

import (
 "fmt"
 "strings"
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

func TestJournalConsultationHoldsTerminalOperation(t *testing.T) {
	d := definition()
	d.MaxMessages, d.MaxTasks, d.MaxPromptIntents = 5, 1, 3
	q := func(id string) Operation {
		return Operation{Kind: "send", Caller: "lead", Message: &Request{ID: id, To: "worker", Kind: Prompt, Content: "test"}}
	}
	data := JournalData{Definition: d, Operations: []Operation{
		q("first"), q("second"),
		{Kind: "create", Caller: "lead", Task: &TaskSpec{ID: "task", Title: "testing", Eligible: []string{"worker"}}},
		{Kind: "claim_lease", Caller: "worker", TaskID: "task", Revision: 1, At: 1},
	}}
	for revision := uint64(2); len(data.Operations) < journalOperationLimit(d)-2; revision++ {
		data.Operations = append(data.Operations, Operation{Kind: "renew", Caller: "worker", TaskID: "task", Revision: revision, At: 1})
	}
	p := filepath.Join(t.TempDir(), "room.json")
	if err := saveJournal(p, data); err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = j.Execute(Operation{Kind: "reserve", Caller: "worker", TaskID: "first"}); err != nil {
		t.Fatal(err)
	}
	j, err = OpenJournal(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []Operation{q("third"), {Kind: "reserve", Caller: "worker", TaskID: "second"}} {
		if _, err := j.Execute(op); err == nil || err.Error() != "journal operation limit exhausted" {
			t.Fatalf("spent terminal slot with %s: %v", op.Kind, err)
		}
	}
	assertJournalTerminal(t, p, j, "first", "success")
}

func TestJournalConsultationHoldsEscapedTerminalBytes(t *testing.T) {
	d := definition()
	d.MaxMessages, d.MaxPromptIntents = 200, 2
	p := filepath.Join(t.TempDir(), "room.json")
	result := strings.Repeat("\x00", maxTerminalResultBytes)
	q := func(id string, kind Kind, content string) Operation {
		return Operation{Kind: "send", Caller: "lead", Message: &Request{ID: id, To: "worker", Kind: kind, Content: content}}
	}
	data := JournalData{Definition: d, Operations: []Operation{q("first", Prompt, "one"), q("second", Prompt, "two")}}
	for i := 0; i < 169; i++ {
		data.Operations = append(data.Operations, q(fmt.Sprintf("filler-%d", i), Message, result))
	}
	if err := saveJournal(p, data); err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = j.Execute(Operation{Kind: "reserve", Caller: "worker", TaskID: "first"}); err != nil {
		t.Fatal(err)
	}
	// Reopen and pause after reservation: neither may release/consume the held bytes.
	j, err = OpenJournal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.SetPaused(true); err != nil {
		t.Fatal(err)
	}
	for _, op := range []Operation{q("overflow", Message, result), {Kind: "reserve", Caller: "worker", TaskID: "second"}} {
		if _, err := j.Execute(op); err == nil || err.Error() != "room storage budget exhausted" {
			t.Fatalf("spent terminal bytes with %s: %v", op.Kind, err)
		}
	}
	assertJournalTerminal(t, p, j, "first", result)
}

func assertJournalTerminal(t *testing.T, p string, j *Journal, id, result string) {
	t.Helper()
	// "interrupted" is the longest supported encoded state.
	op := Operation{Kind: "complete", Caller: "worker", TaskID: id, RunState: "interrupted", Result: result}
	if _, err := j.Execute(op); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenJournal(p)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := reopened.Runs("worker")
	if err != nil || len(runs) != 1 || runs[0].MessageID != id || runs[0].State != op.RunState || runs[0].Result != result {
		t.Fatalf("terminal result was not persisted: count=%d, err=%v", len(runs), err)
	}
}
