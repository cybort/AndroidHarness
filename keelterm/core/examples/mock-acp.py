#!/usr/bin/env python3
"""Deterministic ACP v1 fixture, not a real LLM."""
import json, sys, time

def send(m):
    print(json.dumps({'jsonrpc':'2.0',**m}),flush=True)

def update(sid, **u):
    send({'method':'session/update','params':{'sessionId':sid,'update':u}})

for line in sys.stdin:
    q=json.loads(line); m=q.get('method'); p=q.get('params',{}); i=q.get('id'); sid=p.get('sessionId','mock-session')
    if m=='initialize':
        r={'protocolVersion':1,'agentCapabilities':{'loadSession':True,'promptCapabilities':{},'mcpCapabilities':{}},'authMethods':[]}
    elif m=='session/new': r={'sessionId':'mock-session'}
    elif m=='session/load': r={}
    elif m=='session/prompt':
        update(sid,sessionUpdate='agent_message_chunk',content={'type':'text','text':'ACP fixture received: '})
        update(sid,sessionUpdate='agent_message_chunk',content={'type':'text','text':p['prompt'][0]['text']})
        r={'stopReason':'end_turn'}
    elif m=='session/cancel': continue
    else: r={}
    if i is not None: send({'id':i,'result':r})
