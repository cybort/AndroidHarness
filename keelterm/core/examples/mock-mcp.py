#!/usr/bin/env python3
import json,sys
era = sys.argv[1] if len(sys.argv)>1 else 'legacy'
version = '2026-07-28'
for line in sys.stdin:
 q=json.loads(line); m=q.get('method'); p=q.get('params',{})
 if 'id' not in q:continue
 modern = p.get('_meta',{}).get('io.modelcontextprotocol/protocolVersion') == version
 if (m == 'server/discover' and era == 'legacy') or (m == 'initialize' and era != 'legacy') or (m.startswith('tools/') and modern != (era != 'legacy')):
  print(json.dumps({'jsonrpc':'2.0','id':q['id'],'error':{'code':-32601,'message':'method not supported'}}),flush=True)
  continue
 if m=='server/discover':r={'capabilities':{'tools':{}},'supportedVersions':[version] + (['2025-11-25'] if era == 'dual' else [])}
 elif m=='initialize':r={'protocolVersion':'2025-11-25','capabilities':{'tools':{}},'serverInfo':{'name':'fixture','version':'1'}}
 elif m=='tools/list':r={'tools':[{'name':'echo','description':'Echo','inputSchema':{'type':'object','properties':{'value':{'type':'string'}}}}]}
 elif m=='tools/call':r={'content':[{'type':'text','text':p['arguments']['value']}],'isError':False}
 else:r={}
 if modern:r['resultType']='complete'
 print(json.dumps({'jsonrpc':'2.0','id':q['id'],'result':r}),flush=True)
