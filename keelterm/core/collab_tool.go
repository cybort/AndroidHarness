package main

import (
 "bytes"
 "encoding/json"
 "errors"
 "io"
 "os"
 "strings"
 "keelterm/collab"
)
const collabToolName="collab_orchestrate"
func collabToolDef()Obj{return Obj{"name":collabToolName,"description":"Operate only on explicitly authorized collaboration rooms. Use operation JSON: view, send (message/prompt/delegate/handoff/artifact), create/claim/finish/renew/release/expire/cancel_task, handoff_accept/handoff_reject, workflow/cancel_workflow, cancel_run. Prompt and delegate return a queued or reserved run; use view to read results later. Immediate requires a preconfigured directed edge. No permission delegation or arbitrary agent launch.","inputSchema":Obj{"type":"object","properties":Obj{"room":Obj{"type":"string"},"operation":Obj{"type":"string","description":"JSON operation object. Example: {\"kind\":\"view\"} or {\"kind\":\"send\",\"message\":{\"id\":\"unique-id\",\"to\":\"worker\",\"kind\":\"delegate\",\"delivery\":\"immediate\",\"content\":\"review this\"}}"},"required":[]any{"room","operation"},"additionalProperties":false}}}
func(a *App) roomToolAllowedLocked(j *collab.Journal,sid,origin string)bool{
 d:=j.Definition()
 if !sessionToolAllowed(a.cfg,a.sessions[sid],collabToolName){return false}
 for _,p:=range d.Participants{if p.SessionID==sid{return (origin=="model"&&p.AllowAgentTools)||(origin=="mcp"&&p.AllowMCP)}}
 return false
}
func(a *App) collabToolAvailable(sid string)bool{
 a.mu.Lock();defer a.mu.Unlock()
 entries,e:=os.ReadDir(a.collaborationDir());if e!=nil||len(entries)>32{return false}
 for _,f:=range entries{
  if f.IsDir()||!strings.HasSuffix(f.Name(),".json"){continue}
  j,e:=a.openRoomLocked(strings.TrimSuffix(f.Name(),".json"));if e==nil&&a.roomToolAllowedLocked(j,sid,"model"){return true}
 }
 return false
}
func(a *App) collabTool(sid,origin string,args Obj)(string,error){
 if e:=checkArgs(obj(collabToolDef()["inputSchema"]),args);e!=nil{return "",e}
 raw:=str(args["operation"]);if len(raw)>32768{return "",errors.New("operation too large")}
 var op collab.Operation
 dec:=json.NewDecoder(bytes.NewBufferString(raw));dec.DisallowUnknownFields()
 if e:=dec.Decode(&op);e!=nil{return "",e}
 if e:=dec.Decode(new(any));e!=io.EOF{return "",errors.New("trailing operation data")}
 if op.Caller!=""{return "",errors.New("caller is bound to the session")}
 room:=str(args["room"])
 var v any
 var e error
 if op.Kind=="view"{
  // Check visibility and read in the same critical section.
  a.mu.Lock()
  j,err:=a.openRoomLocked(room)
  if err==nil&&!a.roomToolAllowedLocked(j,sid,origin){err=errors.New("collaboration tool not authorized")}
  if err==nil{
   p,_:=roomParticipant(j.Definition(),sid)
   in,ie:=j.Inbox(p,op.Revision,32);tasks,te:=j.Tasks(p);runs,re:=j.Runs(p);handoffs,he:=j.Handoffs(p);workflows,we:=j.WorkflowRuns(p)
   if ie!=nil{err=ie}else if te!=nil{err=te}else if re!=nil{err=re}else if he!=nil{err=he}else if we!=nil{err=we}else{v=Obj{"participant":p,"inbox":in,"tasks":tasks,"runs":runs,"handoffs":handoffs,"workflowRuns":workflows}}
  }
  a.mu.Unlock();e=err
 }else{v,e=a.roomOperationOrigin(room,sid,op,origin)}
 if e!=nil{return "",e}
 b,e:=json.Marshal(v);if e!=nil{return "",e}
 if len(b)>128<<10{return "",errors.New("collaboration result exceeds output limit; narrow inbox cursor")}
 return string(b),nil
}
