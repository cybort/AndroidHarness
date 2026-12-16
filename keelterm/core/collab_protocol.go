package main

import (
 "crypto/sha256"
 "crypto/subtle"
 "errors"
 "net/http"
 "strings"
 "time"

 "keelterm/collab"
)

type collabScope struct {
 ID string
 Protocol string
 Room string
 Session string
 Target string
 Immediate bool
 Policy uint64
 Expires time.Time
 Digest [32]byte
}
func(a *App) validCollabScopeLocked(origin,room,sid string)(collabScope,bool){
 protocol,id,ok:=strings.Cut(origin,":")
 if !ok{return collabScope{},false}
 v,ok:=a.collabScopes[id]
 return v,ok&&!a.collabStopping&&v.Protocol==protocol&&v.Room==room&&v.Session==sid&&v.Policy==a.cfg.PolicyRevision&&time.Now().Before(v.Expires)
}
func(a *App) issueCollabScope(room,sid,protocol,target string,immediate bool)(Obj,error){
 a.mu.Lock();defer a.mu.Unlock()
 if a.collabStopping||a.origin==""{return nil,errors.New("local GUI required")}
 if protocol!="mcp"&&protocol!="a2a"{return nil,errors.New("unsupported protocol")}
 j,e:=a.openRoomLocked(room);if e!=nil{return nil,e}
 d:=j.Definition()
 p,e:=roomParticipant(d,sid);if e!=nil{return nil,e}
 allowed:=false
 for _,x:=range d.Participants{if x.ID==p&&x.IdentityID!=""{allowed=(protocol=="mcp"&&x.AllowMCP)||(protocol=="a2a"&&x.AllowA2A)}}
 if !allowed||!sessionToolAllowed(a.cfg,a.sessions[sid],collabToolName){return nil,errors.New("participant protocol access not enabled")}
 if protocol=="a2a"{
  allowed=false
  for _,l:=range d.Links{if l.From==p&&l.To==target&&(!immediate||l.ImmediatePrompt){for _,k:=range l.Kinds{if k==collab.Prompt{allowed=true}}}}
  if !allowed{return nil,errors.New("A2A requires an explicitly configured prompt route")}
 }else if target!=""||immediate{return nil,errors.New("MCP target is governed by room routes")}
 if a.collabScopes==nil{a.collabScopes=map[string]collabScope{}}
 for id,x:=range a.collabScopes{if time.Now().After(x.Expires)||x.Policy!=a.cfg.PolicyRevision{delete(a.collabScopes,id)}}
 if len(a.collabScopes)>=32{return nil,errors.New("scope limit exhausted")}
 id,token:=uid(),uid()+uid()
 v:=collabScope{ID:id,Protocol:protocol,Room:room,Session:sid,Target:target,Immediate:immediate,Policy:a.cfg.PolicyRevision,Expires:time.Now().Add(30*time.Minute),Digest:sha256.Sum256([]byte(token))}
 a.collabScopes[id]=v;a.signal()
 return Obj{"id":id,"token":token,"url":a.origin+"/collaboration/"+protocol,"expires":v.Expires,"room":room,"session":sid},nil
}
func(a *App) revokeCollabScope(id string)error{
 a.mu.Lock();defer a.mu.Unlock()
 v,ok:=a.collabScopes[id];if !ok{return errors.New("unknown scope")}
 delete(a.collabScopes,id)
 origin:=v.Protocol+":"+id
 for i:=0;i<len(a.collabPending);{if a.collabPending[i].Origin==origin{a.collabPending=append(a.collabPending[:i],a.collabPending[i+1:]...)}else{i++}}
 for sid,j:=range a.collabActive{if j.Origin==origin{if cancel:=a.running[sid];cancel!=nil{cancel()}}}
 if w:=a.collabWorkflow;w!=nil&&w.Origin==origin{w.Cancel()}
 a.signal();return nil
}
func(a *App) collabScopeList()[]Obj{
 a.mu.Lock();defer a.mu.Unlock()
 out:=[]Obj{}
 for _,v:=range a.collabScopes{out=append(out,Obj{"id":v.ID,"protocol":v.Protocol,"room":v.Room,"session":v.Session,"target":v.Target,"expires":v.Expires})}
 return out
}
func(a *App) authenticateCollabScope(protocol,token string)(collabScope,error){
 if len(token)!=64{return collabScope{},errors.New("invalid scope")}
 digest:=sha256.Sum256([]byte(token))
 a.mu.Lock();defer a.mu.Unlock()
 for _,v:=range a.collabScopes{
  if v.Protocol==protocol&&subtle.ConstantTimeCompare(digest[:],v.Digest[:])==1{
   j,e:=a.openRoomLocked(v.Room)
   if e==nil&&a.roomToolAllowedLocked(j,v.Session,v.Protocol+":"+v.ID){return v,nil}
  }
 }
 return collabScope{},errors.New("scope unavailable")
}
func(a *App) collaborationProtocolHTTP(w http.ResponseWriter,r *http.Request,host,origin,protocol string){
 if r.Host!=host||(r.Header.Get("Origin")!=""&&r.Header.Get("Origin")!=origin)||r.Method!="POST"{http.Error(w,"forbidden",403);return}
 token:=strings.TrimPrefix(r.Header.Get("Authorization"),"Bearer ")
 if !strings.HasPrefix(r.Header.Get("Authorization"),"Bearer "){http.Error(w,"unauthorized",403);return}
 scope,e:=a.authenticateCollabScope(protocol,token);if e!=nil{http.Error(w,"unauthorized",403);return}
 w.Header().Set("Cache-Control","no-store")
 var q RPC
 if e=readBody(w,r,&q);e!=nil{fail(w,e);return}
 if len(q.ID)==0{w.WriteHeader(202);return}
 var v any
 if protocol=="mcp"{v,e=a.collabMCP(scope,q)}else{v,e=a.collabA2A(scope,q)}
 reply:=Obj{"jsonrpc":"2.0","id":q.ID}
 if e!=nil{reply["error"]=Obj{"code":-32000,"message":e.Error()}}else{reply["result"]=v}
 write(w,reply)
}
func(a *App) collabMCP(s collabScope,q RPC)(any,error){
 switch q.Method{
 case "initialize":
  ver:=str(q.Params["protocolVersion"]);if ver!="2025-03-26"&&ver!="2025-06-18"&&ver!="2025-11-25"{ver="2025-11-25"}
  return Obj{"protocolVersion":ver,"capabilities":Obj{"tools":Obj{"listChanged":false}},"serverInfo":Obj{"name":"keelterm-collaboration","version":"0.7-preview"}},nil
 case "ping":return Obj{},nil
 case "tools/list":return Obj{"tools":[]Obj{collabToolDef()}},nil
 case "tools/call":
  if str(q.Params["name"])!=collabToolName{return nil,errors.New("tool not exposed")}
  args:=obj(q.Params["arguments"])
  if str(args["room"])!=s.Room&&str(args["room"])!=""{return nil,errors.New("room outside scope")}
  out,e:=a.collabTool(s.Session,"mcp:"+s.ID,args)
  if e!=nil{return Obj{"content":[]Obj{{"type":"text","text":e.Error()}},"isError":true},nil}
  return Obj{"content":[]Obj{{"type":"text","text":out}},"isError":false},nil
 default:return nil,errors.New("method not supported")
 }
}
// A bounded A2A 0.3 JSON-RPC task bridge, not full A2A conformance.
func(a *App) collabA2A(s collabScope,q RPC)(any,error){
 origin:="a2a:"+s.ID
 switch q.Method{
 case "message/send":
  m:=obj(q.Params["message"])
  if str(m["role"])!="user"||str(m["taskId"])!=""||(str(m["contextId"])!=""&&str(m["contextId"])!=s.Room){return nil,errors.New("unsupported A2A message context or role")}
  cfg:=obj(q.Params["configuration"]);if cfg["blocking"]==true||cfg["pushNotificationConfig"]!=nil{return nil,errors.New("blocking or push notification not supported")}
  id:="a2a-"+str(m["messageId"]);if str(m["messageId"])==""||!roomIDPattern.MatchString(id){return nil,errors.New("invalid message ID")}
  var body strings.Builder
  parts:=arr(m["parts"]);if len(parts)<1||len(parts)>16{return nil,errors.New("text parts required")}
  for _,v:=range parts{p:=obj(v);if str(p["kind"])!="text"{return nil,errors.New("only text parts supported")};if body.Len()>0{body.WriteByte('\n')};body.WriteString(str(p["text"]));if body.Len()>16384{return nil,errors.New("message too large")}}
  delivery:=collab.Queued;if s.Immediate{delivery=collab.Immediate}
  _,e:=a.roomOperationOrigin(s.Room,s.Session,collab.Operation{Kind:"send",Message:&collab.Request{ID:id,To:s.Target,Kind:collab.Prompt,Delivery:delivery,Content:body.String()}},origin)
  if e!=nil{return nil,e};return a.a2aTask(s,id)
 case "tasks/get":return a.a2aTask(s,str(q.Params["id"]))
 case "tasks/cancel":
  id:=str(q.Params["id"]);if _,e:=a.a2aTask(s,id);e!=nil{return nil,e}
  if _,e:=a.roomOperationOrigin(s.Room,s.Session,collab.Operation{Kind:"cancel_run",TaskID:id},origin);e!=nil{return nil,e};return a.a2aTask(s,id)
 default:return nil,errors.New("A2A method not supported")
 }
}
func(a *App) a2aTask(s collabScope,id string)(Obj,error){
 a.mu.Lock();defer a.mu.Unlock()
 j,e:=a.openRoomLocked(s.Room);if e!=nil{return nil,e}
 if !a.roomToolAllowedLocked(j,s.Session,"a2a:"+s.ID)||!strings.HasPrefix(id,"a2a-"){return nil,errors.New("task outside scope")}
 p,_:=roomParticipant(j.Definition(),s.Session)
 m,e:=j.MessageFor(p,id)
 if e!=nil||m.From!=p||m.To!=s.Target||m.Kind!=collab.Prompt{return nil,errors.New("task outside scope")}
 runs,e:=j.Runs(p);if e!=nil{return nil,e}
 state,result:="submitted",""
 for _,v:=range runs{if v.MessageID==id{switch v.State{case "reserved":state="working";active:=false;for _,j:=range a.collabActive{if j.Room==s.Room&&j.Message==id{active=true;break}};if !active{state="failed";result="interrupted or unconfirmed execution"};case "done":state="completed";result=v.Result;case "cancelled":state="canceled";result=v.Result;default:state="failed";result=v.Result};break}}
 task:=Obj{"kind":"task","id":id,"contextId":s.Room,"status":Obj{"state":state}}
 if result!=""{task["artifacts"]=[]Obj{{"artifactId":id+"-result","parts":[]Obj{{"kind":"text","text":result}}}}}
 return task,nil
}
