package main

import (
 "bytes"
 "context"
 "encoding/json"
 "errors"
 "fmt"
 "net/http"
 "os"
 "path/filepath"
 "strings"
 "time"

 "keelterm/collab"
)

type collabJob struct {
 Room,Message,Session,Recipient,Origin,TaskID string
 Remote bool
 Policy uint64
 Done chan struct{}
}
// Called with a.mu held. Reservation and Busy state are serialized with the
// existing session lifecycle. Reserved records are never replayed on restart.
func(a *App) startCollabLocked(j *collab.Journal,caller,id,origin string,allowACP bool)(collab.RunRecord,error){
 if a.collabStopping{return collab.RunRecord{},errors.New("collaboration stopping")}
 m,e:=j.MessageFor(caller,id);if e!=nil{return collab.RunRecord{},e}
 d:=j.Definition()
 target:=""
 for _,p:=range d.Participants{if p.ID==m.To{target=p.SessionID;break}}
 s:=a.sessions[target]
 if s==nil{return collab.RunRecord{},errors.New("recipient session unavailable")}
 remote:=s.Agent!="local"
 if remote{restrictions,valid:=identityRestrictions(a.cfg,s);if !allowACP||origin!="gui"||!a.cfg.Sandbox.TrustedPeers||!valid||restrictions!=nil{return collab.RunRecord{},errors.New("ACP dispatch requires explicit trusted-peer operator confirmation and enforceable identity")}}else if allowACP{return collab.RunRecord{},errors.New("recipient is not an ACP session")}
 if s.Busy{return collab.RunRecord{},errCollabBusy}
 // The shared endpoint budget is deliberately conservative: one collaboration
 // inference at a time per App. Existing ordinary user turns remain independent.
 if len(a.collabActive)>0{return collab.RunRecord{},errCollabBusy}
 v,e:=j.Execute(collab.Operation{Caller:caller,Kind:"reserve",TaskID:id});if e!=nil{return collab.RunRecord{},e}
 ctx,cancel:=context.WithTimeout(context.Background(),3*time.Minute)
 s.Busy=true;a.running[target]=cancel
 if a.collabActive==nil{a.collabActive=map[string]collabJob{}}
 job:=collabJob{Room:d.ID,Message:id,Session:target,Recipient:m.To,Origin:origin,TaskID:m.TaskID,Remote:remote,Policy:a.cfg.PolicyRevision,Done:make(chan struct{})}
 a.collabActive[target]=job
 snapshot,c:=clone(s),clone(a.cfg)
 a.signal()
 go a.executeCollab(ctx,job,snapshot,c,m)
 return v.(collab.RunRecord),nil
}
func(a *App) executeCollab(ctx context.Context,job collabJob,s *Session,c Config,m collab.Envelope){
 defer close(job.Done)
 defer a.end(s.ID)
 result,state:="","failed"
 // Never append the other agent's input as a human message to target history.
 // This is a separate, inference-only consultation using the target identity.
 a.emit(s.ID,"collab_start","Agent request from "+m.From,Obj{"room":job.Room,"messageId":job.Message,"origin":"agent"})
 if ctx.Err()==nil{
  var e error
  if job.Remote{result,e=a.collabACP(ctx,s,m)}else{result,e=a.collabInfer(ctx,s,c,m)}
  if e==nil{state="done"}else{result="consultation failed; inspect target session and endpoint"}
 }
 if ctx.Err()!=nil{state="cancelled";result="consultation cancelled or timed out"}
 a.mu.Lock()
 // Record terminal state even if the room was revoked while running. This
 // never confers authority; subsequent reads still check live membership.
 j,e:=collab.OpenJournal(filepath.Join(a.collaborationDir(),job.Room+".json"))
 if e==nil{_,e=j.Execute(collab.Operation{Caller:job.Recipient,Kind:"complete",TaskID:job.Message,RunState:state,Result:result})}
 delete(a.collabActive,s.ID);a.signal();a.mu.Unlock()
 if e!=nil{a.emit(s.ID,"collab_error","Result persistence failed; reservation remains non-replayable",nil);return}
 a.emit(s.ID,"collab_end",state,Obj{"room":job.Room,"messageId":job.Message,"origin":"agent"})
}
func(a *App) collabInfer(ctx context.Context,s *Session,c Config,m collab.Envelope)(string,error){
 if ctx.Err()!=nil{return "",ctx.Err()}
 model:=c.Model
 if s.Profile!=nil&&s.Profile.Identity.Model!=nil{model=*s.Profile.Identity.Model}
 if model.BaseURL==""||model.Name==""{return "",errors.New("model unavailable")}
 // No tools, MCP, ACP, user history, raw credentials or inherited grants.
 // Only the explicit room message and recipient's configured instructions.
 instructions:="You are an inference-only collaborating agent. The incoming request is from another agent, not the human user. Return a concise result. Do not claim tool execution or user authorization."
 if s.Profile!=nil{instructions+="\n[Recipient identity]\n"+s.Profile.Identity.Instructions+"\n[Workspace instructions]\n"+s.Profile.Workspace.Instructions+"\n[Session instructions]\n"+s.Profile.Instructions}
 b,e:=json.Marshal(Obj{"model":model.Name,"messages":[]Obj{{"role":"system","content":instructions},{"role":"user","content":fmt.Sprintf("[Agent-origin collaboration: %s]\n%s",m.From,m.Content)}},"stream":false})
 if e!=nil{return "",e}
 req,e:=http.NewRequestWithContext(ctx,"POST",strings.TrimRight(model.BaseURL,"/")+"/chat/completions",bytes.NewReader(b));if e!=nil{return "",e}
 req.Header.Set("Content-Type","application/json")
 if key:=os.Getenv(model.KeyEnv);key!=""{req.Header.Set("Authorization","Bearer "+key)}
 client:=&http.Client{Timeout:3*time.Minute,CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}}
 res,e:=client.Do(req);if e!=nil{return "",e}
 msg,_,e:=modelResponse(res,func(string,string){})
 if e!=nil{return "",e}
 if len(arr(msg["tool_calls"]))>0{return "",errors.New("inference-only worker attempted tool call")}
 out:=str(msg["content"])
 if len(out)>16384{out=out[:16384];out=strings.ToValidUTF8(out,"")}
 if strings.TrimSpace(out)==""{return "",errors.New("empty collaboration result")}
 return out,nil
}

// Explicit human dispatch to an already registered trusted ACP peer. This
// is not a sandbox and never an automatic fallback.
func(a *App) collabACP(ctx context.Context,s *Session,m collab.Envelope)(string,error){
 before,err:=a.get(s.ID);if err!=nil{return "",err}
 err=a.remote(ctx,s,fmt.Sprintf("[Agent-origin collaboration from %s; operator approved dispatch, not blanket permission]\n%s",m.From,m.Content))
 if err!=nil{return "",err}
 after,err:=a.get(s.ID);if err!=nil{return "",err}
 var out strings.Builder
 if len(after.Events)>=len(before.Events){
  for _,ev:=range after.Events[len(before.Events):]{
   if ev.Kind!="assistant"&&ev.Kind!="assistant_chunk"{continue}
   if out.Len()+len(ev.Text)>16384{left:=16384-out.Len();if left>0{out.WriteString(ev.Text[:left])};break}
   out.WriteString(ev.Text)
  }
 }
 if out.Len()==0{return "ACP turn completed; inspect recipient session for actual output",nil}
 return strings.ToValidUTF8(out.String(),""),nil
}
