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
func collabToolDef() Obj {
 return Obj{
  "name":collabToolName,
  "description":"Operate only on explicitly authorized rooms. Operations: list, view, send, create/claim/finish/renew/release/expire/cancel_task, handoff_accept/handoff_reject, workflow/cancel_workflow, cancel_run. Prompt and delegate return queued or reserved runs; view reads results. Immediate requires a preconfigured directed edge. No permission delegation or arbitrary agent launch.",
  "inputSchema":Obj{
   "type":"object",
   "properties":Obj{
    "room":Obj{"type":"string","description":"Authorized room ID; empty string for list"},
    "operation":Obj{"type":"string","description":"JSON operation object. Example: {\"kind\":\"list\"} or {\"kind\":\"view\"}"},
   },
   "required":[]any{"room","operation"},
   "additionalProperties":false,
  },
 }
}
func(a *App) roomToolAllowedLocked(j *collab.Journal,sid,origin string)bool{
 d:=j.Definition()
 if !sessionToolAllowed(a.cfg,a.sessions[sid],collabToolName){return false}
 for _,p:=range d.Participants{if p.SessionID==sid{
  if p.IdentityID==""{return false} // legacy unpinned rooms are operator-only
  if origin=="model"{return p.AllowAgentTools}
  scope,ok:=a.validCollabScopeLocked(origin,d.ID,sid);return ok&&((scope.Protocol=="mcp"&&p.AllowMCP)||(scope.Protocol=="a2a"&&p.AllowA2A))
 }}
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
 if op.Kind=="list"{
  a.mu.Lock()
  out:=[]Obj{}
  entries,_:=os.ReadDir(a.collaborationDir())
  if len(entries)<=32{for _,f:=range entries{
   if f.IsDir()||!strings.HasSuffix(f.Name(),".json"){continue}
   j,err:=a.openRoomLocked(strings.TrimSuffix(f.Name(),".json"))
   if err==nil&&a.roomToolAllowedLocked(j,sid,origin){
    d:=j.Definition();p,_:=roomParticipant(d,sid)
    routes:=[]collab.Link{};for _,l:=range d.Links{if l.From==p{routes=append(routes,l)}}
    ws:=[]collab.Workflow{};for _,w:=range d.Workflows{if w.Initiator==p{ws=append(ws,w)}}
    out=append(out,Obj{"room":d.ID,"participant":p,"routes":routes,"workflows":ws})
   }
  }}
  a.mu.Unlock();v=out
 }else if op.Kind=="view"{
  // Check visibility and read in the same critical section.
  a.mu.Lock()
  j,err:=a.openRoomLocked(room)
  if err==nil&&!a.roomToolAllowedLocked(j,sid,origin){err=errors.New("collaboration tool not authorized")}
  if err==nil{
   p,_:=roomParticipant(j.Definition(),sid)
   in,ie:=j.Inbox(p,op.Revision,32);tasks,te:=j.Tasks(p);runs,re:=j.Runs(p);handoffs,he:=j.Handoffs(p);workflows,we:=j.WorkflowRuns(p);a.annotateRunsLocked(room,runs);a.annotateWorkflowsLocked(room,workflows)
   if ie!=nil{err=ie}else if te!=nil{err=te}else if re!=nil{err=re}else if he!=nil{err=he}else if we!=nil{err=we}else{v=Obj{"participant":p,"inbox":in,"tasks":tasks,"runs":runs,"handoffs":handoffs,"workflowRuns":workflows}}
  }
  a.mu.Unlock();e=err
 }else{v,e=a.roomOperationOrigin(room,sid,op,origin)}
 if e!=nil{return "",e}
 b,e:=json.Marshal(v);if e!=nil{return "",e}
 if len(b)>128<<10{return "",errors.New("collaboration result exceeds output limit; narrow inbox cursor")}
 return string(b),nil
}
