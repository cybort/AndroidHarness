#!/usr/bin/env python3
import json,sys,time

def send(m):print(json.dumps({'jsonrpc':'2.0',**m}),flush=True)
def update(sid,**u):send({'method':'session/update','params':{'sessionId':sid,'update':u}})
for line in sys.stdin:
 q=json.loads(line);m=q.get('method');p=q.get('params',{});sid=p.get('sessionId','v2-session');i=q.get('id')
 if m=='initialize':r={'protocolVersion':2,'info':{'name':'fixture','version':'1'},'capabilities':{'session':{}}}
 elif m=='session/new':r={'sessionId':'v2-session'}
 elif m=='session/resume':update(sid,sessionUpdate='state_update',state='idle');r={}
 elif m=='session/prompt':
  send({'id':i,'result':{'messageId':'u1'}});update(sid,sessionUpdate='state_update',state='running');update('child',sessionUpdate='state_update',state='idle');time.sleep(.12);update(sid,sessionUpdate='agent_message_chunk',messageId='a1',content={'type':'text','text':'v2 completed'});update(sid,sessionUpdate='state_update',state='idle',stopReason='end_turn');continue
 else:r={}
 if i is not None:send({'id':i,'result':r})
