#!/usr/bin/env python3
import json,sys
for line in sys.stdin:
 q=json.loads(line); m=q.get('method'); p=q.get('params',{})
 if 'id' not in q:continue
 if m=='initialize':r={'protocolVersion':'2025-11-25','capabilities':{'tools':{}},'serverInfo':{'name':'fixture','version':'1'}}
 elif m=='tools/list':r={'tools':[{'name':'echo','description':'Echo','inputSchema':{'type':'object','properties':{'value':{'type':'string'}}}}]}
 elif m=='tools/call':r={'content':[{'type':'text','text':p['arguments']['value']}],'isError':False}
 else:r={}
 print(json.dumps({'jsonrpc':'2.0','id':q['id'],'result':r}),flush=True)
