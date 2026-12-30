'use strict';
const $=id=>document.getElementById(id);let token=location.hash.slice(1)||sessionStorage.getItem('keel-token')||'';if(location.hash){sessionStorage.setItem('keel-token',token);history.replaceState(null,'',location.pathname)}let state=null,current=null,session=null,signature='',modalAction=null,polling=null;let sessionView=sessionStorage.getItem('keel-session-view')||'session';let sessionFeed=null,sessionFeedId=null,refreshTimer=null;
const el=(tag,text,cls)=>{let e=document.createElement(tag);if(text!=null)e.textContent=text;if(cls)e.className=cls;return e};
class ConfigConflict extends Error {}
async function api(path,body,signal){let r=await fetch('/api/'+path,{signal,method:body===undefined?'GET':'POST',headers:{Authorization:'Bearer '+token,'Content-Type':'application/json'},body:body===undefined?undefined:JSON.stringify(body)});if(path==='config'&&r.status===409)throw new ConfigConflict();if(!r.ok){let msg=await r.text();try{msg=JSON.parse(msg).error||msg}catch{}throw Error(msg)}return r.json()}
let toastTimer;function toast(s){$('toast').textContent=s;$('toast').style.display='block';clearTimeout(toastTimer);toastTimer=setTimeout(()=>$('toast').style.display='none',4500)}
function btn(text,fn){let b=el('button',text);b.type='button';b.onclick=fn;return b}function label(text,control){let l=el('label',text);$('dialogBody').append(l,control);return control}function input(value='',placeholder=''){let e=el('input');e.value=value;e.placeholder=placeholder;return e}function area(value,rows=12){let e=el('textarea');e.value=value;e.rows=rows;return e}function select(values){let e=el('select');for(let [v,t] of values){let o=el('option',t);o.value=v;e.append(o)}return e}
function dialog(title,action){$('dialogTitle').textContent=title;$('dialogBody').replaceChildren();modalAction=action;$('submit').textContent='确认';$('submit').disabled=false;if(!$('modal').open)$('modal').showModal()}
$('close').onclick=()=>$('modal').close();$('dialogForm').onsubmit=async e=>{e.preventDefault();$('submit').disabled=true;try{let keep=await modalAction();if(keep!==false)$('modal').close();await refresh()}catch(e){
  if(e instanceof ConfigConflict){
    const warning=$('configConflict')||el('p','配置已在其他窗口更改。请先复制你的修改，刷新页面后再重新应用。');
    warning.id='configConflict';
    warning.setAttribute('role','alert');
    $('dialogBody').append(warning);
    warning.scrollIntoView({block:'nearest'});
  }else toast(e.message)
}finally{$('submit').disabled=false}};
const saveWarning=el('div','会话未保存，关闭后可能丢失。请检查存储空间和权限。');
saveWarning.id='saveWarning';
saveWarning.setAttribute('role','alert');
saveWarning.hidden=true;
const retrySave=btn('重试保存',async()=>{
 retrySave.disabled=true;
 try{await api('retry-save',{});await refresh()}
 catch(e){toast('保存失败：'+e.message)}
 finally{retrySave.disabled=false}
});
saveWarning.append(retrySave);
$('permissions').before(saveWarning);

let seenScheduleNotices=null;
function showScheduleNotices(sessions){
 const next=new Set(),changed=[];
 for(const s of sessions)for(const id of s.scheduleNotices||[]){
  next.add(id);
  if(seenScheduleNotices&&!seenScheduleNotices.has(id))changed.push(s.title);
 }
 seenScheduleNotices=next;
 if(changed.length)toast('定时任务有新报告 · '+[...new Set(changed)].join('、'));
}
function selectSession(id){
 polling?.abort();
 polling=null;
 current=id;
 resetSession();
 renderSessionList();
}
function resetSession(){
 session=null;
 watchSession(null);
 $('terminalPanel').hidden=true;
 render();
}
async function refresh(){
 if(polling)return;
 const request=new AbortController();
 polling=request;
 try{
  const preferenceEpoch=predictionEpoch;
  const next=await api('state',undefined,request.signal);
  if(request.signal.aborted)return;
  state=next;
  saveWarning.hidden=!state.savePending;
  if(!predictionSaving&&preferenceEpoch===predictionEpoch)predictionsEnabled=state.predictionsEnabled===true;
  showScheduleNotices(state.sessions);
  $('status').textContent='● ONLINE · '+state.sessions.length+' sessions · WASI '+(state.executionBackends?.wazero?.available?'ON':'OFF')+' · NATIVE '+(state.config.sandbox?.trustedNative?'ON':'OFF');
  renderPermissions();
  if(!current||!state.sessions.some(x=>x.id===current)){
   current=state.sessions[0]?.id||null;
   resetSession();
  }
  renderSessionList();
  const selected=$('tools').value;
  const ts=select([['','执行已注册工具…'],...state.tools.filter(x=>x.available!==false).map(x=>[x.name,x.name+(x.backend==='wazero'?' · WASI':'')])]);
  $('tools').replaceChildren(...ts.children);
  $('tools').value=selected;
  if(!current)return;
  const data=await api('session?id='+encodeURIComponent(current),undefined,request.signal);
  if(request.signal.aborted||data.id!==current)return;
  session=data;
  render();
  watchSession(current);
 }catch(e){
  if(request.signal.aborted)return;
  $('status').textContent='○ OFFLINE';
  if(!state)toast(e.message+' — 请使用启动时显示的 GUI URL');
 }finally{
  if(polling===request)polling=null;
 }
}
let predictionsEnabled=false,predictionSaving=false,predictionEpoch=0;
let replySignature='';
function renderReplies(){
 const toggle=$('predict'),box=$('replies'),draft=$('prompt');
 toggle.disabled=!state||predictionSaving||session?.agent!=='local';
 toggle.setAttribute('aria-pressed',String(predictionsEnabled&&!toggle.disabled));
 const choices=predictionsEnabled&&!toggle.disabled&&session.id===current&&!session.busy&&!draft.value
   ? session.replies||[] : [];
 const key=JSON.stringify([current,choices]);
 if(key===replySignature)return;
 replySignature=key;
 box.hidden=!choices.length;
 box.replaceChildren(...choices.map(text=>btn(text,()=>{
   if(replySignature!==key||draft.value||session?.busy||session?.id!==current)return;
   draft.value=text;
   draft.dispatchEvent(new Event('input',{bubbles:true}));
   draft.focus();
 })));
 const events=$('events');
 if(events.scrollHeight-events.scrollTop-events.clientHeight<130)events.scrollTop=events.scrollHeight;
}
$('predict').onclick=async()=>{
 if(!state||predictionSaving||session?.agent!=='local')return;
 predictionSaving=true;predictionEpoch++;
 const enabled=!predictionsEnabled;
 renderReplies();
 try{
   const result=await api('predictions',{enabled});
   predictionsEnabled=result.enabled===true;
   if(!predictionsEnabled&&session)delete session.replies;
   toast(predictionsEnabled?'已开启预测 · 每回合额外调用一次当前模型':'已关闭回复预测');
 }catch(e){toast(e.message)}finally{predictionSaving=false;predictionEpoch++;renderReplies();scheduleRefresh()}
};
$('prompt').addEventListener('input',renderReplies);
function render(){
 let s=session;
 renderReplies();
 for(const id of ['terminalBtn','mcpInspect','schedules','collaboration'])$(id).disabled=!!current&&!s;
 for(const id of ['send','runTool','cancel','rename','delete'])$(id).disabled=!s||(id==='cancel'?!s.busy:id!=='rename'&&s.busy);
 $('busy').textContent=s?.busy?'● RUNNING':'';
 $('title').textContent=s?.title||state.sessions.find(x=>x.id===current)?.title||'KeelTerm';
 $('forkSession').disabled=$('takeoverSession').disabled=!s||s.busy||s.agent!=='local';
 $('meta').textContent=s?`${s.profile?.identity?.name||'Default'}@${s.profile?.identity?.revision||1} · ${s.profile?.workspace?.name||s.cwd} · ${s.agent}${s.skills?.length?' · '+s.skills.join(', '):''}`:current?'正在加载会话…':'选择或创建一个会话';
 if(!s){
  $('events').replaceChildren();
  if(!current)$('events').append(el('div','创建会话以开始。','welcome'));
  signature='';
  return;
 }
 let sig=s.id+':'+s.events.length+':'+s.events.at(-1)?.at;if(sig===signature)return;signature=sig;let box=$('events'),bottom=box.scrollHeight-box.scrollTop-box.clientHeight<130;box.replaceChildren();for(let ev of s.events){if(['assistant_chunk','reasoning_chunk'].includes(ev.kind)&&box.lastElementChild?.classList.contains(ev.kind)&&box.lastElementChild.dataset.messageId===(ev.data?.messageId||'')){box.lastElementChild.querySelector('pre').textContent+=ev.text;continue}let d=el('article',null,'event '+ev.kind);d.dataset.messageId=ev.data?.messageId||'';d.append(el('label',({user:'YOU',assistant:'AGENT',assistant_chunk:'AGENT',reasoning_chunk:'REASONING',tool_start:'TOOL ↗',tool_end:'TOOL ↙',acp_update:'ACP EVENT',error:'ERROR'})[ev.kind]||ev.kind));d.append(el('pre',ev.text||''));if(ev.data&&['tool_start','acp_update','sandbox_audit','identity_changed'].includes(ev.kind)){let details=el('details');details.append(el('summary','JSON'),el('pre',JSON.stringify(ev.data,null,2)));d.append(details)}box.append(d)}if(bottom||s.events.length<3)box.scrollTop=box.scrollHeight}
$('menu').onclick=()=>$('side').classList.toggle('open');$('new').onclick=()=>{if(!state)return;let title,cwd,agent,identity,workspace,instructions,checks=[];dialog('新建会话',async()=>{let s=await api('new',{title:title.value,cwd:cwd.value,agent:agent.value,identityId:identity.value,workspaceId:workspace.value,instructions:instructions.value,skills:checks.filter(x=>x.checked).map(x=>x.value)});selectSession(s.id);$('side').classList.remove('open')});title=label('名称',input('New session'));workspace=label('工作区',select([['','临时目录'],...(state.config.workspaces||[]).map(w=>[w.id,w.name])]));cwd=label('工作目录（留空为启动目录）',input('','绝对路径'));identity=label('身份',select([['','工作区默认 / Default'],['default','Default'],...(state.config.identities||[]).map(i=>[i.id,i.name+' @'+i.revision])]));agent=label('Harness',select([['','身份默认'],['local','Local model'],...state.config.agents.map(x=>[x.name,'ACP · '+x.name])]));workspace.onchange=()=>{cwd.disabled=!!workspace.value};instructions=label('任务专属指令（可空）',area('',3));$('dialogBody').append(el('p','附加 Skills（继承身份配置，不自动执行脚本）'));for(let s of state.skills){let l=el('label');let c=el('input');c.type='checkbox';c.value=s.name;l.append(c,document.createTextNode(' '+s.name+' — '+s.description));$('dialogBody').append(l);checks.push(c)}};

$('settings').onclick=()=>{if(!state)return;let config=structuredClone(state.config),editor,active='model';function flush(){if(editor)config[active]=JSON.parse(editor.value)}function tab(k){try{flush()}catch(e){toast(e.message);return}active=k;for(let b of tabs.children)b.classList.toggle('active',b.dataset.key===k);editor.value=JSON.stringify(config[k]??(['mcpServers','identities','workspaces'].includes(k)?[]:k==='sandbox'?{}:null),null,2);help.textContent=({model:'OpenAI 兼容 API，baseUrl 包含 /v1；密钥通过 keyEnv 环境变量读取。',tools:'JSON 数组。enabled 启用；allowModel 允许模型调用；exposeMcp 显式对外暴露。args 中可使用 {{参数名}}。native 保留原有受信执行；linux-bwrap 使用隔离后端；shellAllow 可选限制原生命令，隔离 Shell 必须通过 Judge。',agents:'JSON 数组：name, command, args, connectLocalMcp。仅启动可信 ACP 程序。protocolVersion: 2 启用预览协议，默认 1。',mcpServers:'MCP Client：name, transport (stdio/http), command/args 或 url, keyEnv, enabled, allowModel, allowAcp, tools 白名单。',skillDirs:'JSON 数组：Skill 根目录绝对路径。每个子目录包含 SKILL.md。',mcpToken:'JSON 字符串：HTTP MCP Bearer token；空字符串关闭 HTTP MCP。',identities:'身份配置数组：id,name,revision,instructions,model,skills,harness,allowedTools。版本由服务端维护。',workspaces:'工作区配置：id,name,root,instructions,defaultIdentity。root 为绝对路径。',sandbox:'受信原生/ACP/MCP 与受限文件/网络能力独立开关。'})[k]};dialog('配置 · Registry',async()=>{flush();await api('config',config);toast('已保存')});let tabs=el('div',null,'tabs');for(let [k,t] of [['model','模型'],['identities','身份'],['workspaces','工作区'],['sandbox','沙箱策略'],['tools','工具'],['agents','ACP'],['skillDirs','Skills'],['mcpServers','MCP Client'],['mcpToken','MCP Server']]){let b=btn(t,()=>tab(k));b.dataset.key=k;tabs.append(b)}$('dialogBody').append(tabs);let help=el('p');$('dialogBody').append(help);editor=area(JSON.stringify(config.model,null,2),15);$('dialogBody').append(editor);tab('model');let example=btn('插入工具示例',()=>{if(active!=='tools')tab('tools');try{let xs=JSON.parse(editor.value);xs.push({name:'git_status',description:'Read git status',command:'git',args:['status','--short'],inputSchema:{type:'object',properties:{},additionalProperties:false},enabled:true,allowModel:false,exposeMcp:false,timeoutSeconds:15});editor.value=JSON.stringify(xs,null,2)}catch(e){toast(e.message)}});$('dialogBody').append(example,el('p','MCP endpoint: '+state.mcpUrl),el('p','Data: '+state.dataDir));$('side').classList.remove('open')};
$('rename').onclick=()=>{if(!session)return;let s=session,i;dialog('重命名',()=>api('rename',{id:s.id,title:i.value}));i=label('会话名称',input(s.title))};$('delete').onclick=()=>{if(!session)return;let s=session;dialog('删除会话',()=>api('delete',{id:s.id}));$('dialogBody').append(el('p','确认永久删除本地会话 '+s.title+'？不会删除外部 Harness 的历史。'))};
$('send').onclick=async()=>{if(!session||session.busy)return;let p=$('prompt').value;if(!p.trim())return;try{$('send').disabled=true;let target=session;await api('prompt',{id:target.id,prompt:p,predictReplies:!predictionSaving&&predictionsEnabled&&target.agent==='local'});delete target.replies;if(current===target.id&&$('prompt').value===p)$('prompt').value='';renderReplies();await refresh()}catch(e){toast(e.message);$('send').disabled=!session||session.busy}};$('prompt').onkeydown=e=>{if(e.key==='Enter'&&(e.ctrlKey||e.metaKey)){e.preventDefault();$('send').click()}};$('cancel').onclick=async()=>{try{await api('cancel',{id:current});refresh()}catch(e){toast(e.message)}};$('runTool').onclick=()=>{let tool=state?.tools.find(t=>t.name===$('tools').value);if(!session||!tool)return;let s=session,args;dialog('执行 '+tool.name,()=>api('tool',{id:s.id,name:tool.name,arguments:JSON.parse(args.value)}));$('dialogBody').append(el('p',tool.description),el('pre',JSON.stringify(tool.inputSchema,null,2)));args=label('参数 JSON',area('{}',5))};refresh();setInterval(refresh,5000);watchState();

function renderPermissions(){let box=$("permissions");box.replaceChildren();for(let p of state.permissions||[]){let d=el("div");let s=state.sessions.find(x=>x.id===p.session);d.append(el("b",(p.request.kind==="local_tool"?"工具权限请求 · ":"ACP 权限请求 · ")+(s?.title||p.session)));let detail=el("details");detail.append(el("summary",p.request.toolCall?.title||"查看工具调用"),el("pre",JSON.stringify(p.request.toolCall||p.request,null,2)));d.append(detail);let answer=async option=>{try{await api("permission",{id:p.id,optionId:option});refresh()}catch(e){toast(e.message)}};for(let o of p.request.options||[])d.append(btn(o.name||o.optionId,()=>answer(o.optionId)));d.append(btn("取消",()=>answer("")));box.append(d)}}

// Native clients can consume the same authenticated feed. Fetch supports bearer headers unlike EventSource.
async function consumeEvents(path,signal,onUpdate){let r=await fetch('/api/'+path,{headers:{Authorization:'Bearer '+token,Accept:'text/event-stream'},signal});if(!r.ok||!r.body)throw Error('event stream unavailable');let rd=r.body.getReader(),dec=new TextDecoder(),buf='';try{while(true){let x=await rd.read();if(x.done)break;buf+=dec.decode(x.value,{stream:true});let i;while((i=buf.indexOf('\n\n'))>=0){let frame=buf.slice(0,i);buf=buf.slice(i+2);let data=frame.split('\n').filter(l=>l.startsWith('data: ')).map(l=>l.slice(6)).join('\n');if(data)onUpdate(JSON.parse(data))}}}finally{await rd.cancel().catch(()=>{})}}
function scheduleRefresh(){if(refreshTimer!==null)return;refreshTimer=setTimeout(()=>{refreshTimer=null;refresh()},180)}
async function watchState(){while(true){try{await consumeEvents('events',undefined,()=>scheduleRefresh())}catch(e){if(!state)console.debug(e)}await new Promise(r=>setTimeout(r,1500))}}
function watchSession(id){if(id===sessionFeedId)return;sessionFeed?.abort();sessionFeedId=id;sessionFeed=null;if(!id)return;let ctl=new AbortController();sessionFeed=ctl;const loop=async()=>{while(!ctl.signal.aborted){try{let cursor=session?.id===id?session.events.length:0;await consumeEvents('events?id='+encodeURIComponent(id)+'&cursor='+cursor,ctl.signal,v=>{if(ctl.signal.aborted||current!==id||session?.id!==id)return;if(v.deleted){scheduleRefresh();return}if(v.cursor===session.events.length){if(v.busy||v.events?.length)delete session.replies;session.events.push(...(v.events||[]));session.busy=v.busy;session.title=v.title;render()}else if(v.next>session.events.length||v.cursor===0){scheduleRefresh()}})}catch(e){if(ctl.signal.aborted)return;console.debug(e)}await new Promise(r=>setTimeout(r,800))}};loop()}

window.keelUI={api,getSession:()=>session,toast};

$('mcpInspect').onclick=()=>{let servers=(state?.config?.mcpServers||[]).filter(s=>s.enabled);if(!servers.length){toast('请先配置并启用 MCP Client');return}let srv,op,name,args,out;dialog('MCP Client',async()=>{let p={id:current,server:srv.value,operation:op.value};if(op.value==='resources/read')p.uri=name.value;else if(op.value!=='inspect'){p.name=name.value;p.arguments=JSON.parse(args.value)}let r=await api('mcp/operation',p);out.textContent=JSON.stringify(r,null,2);return false});srv=label('Server',select(servers.map(s=>[s.name,s.name])));op=label('Operation',select([['inspect','发现工具 / 资源 / Prompts'],['tools/call','调用工具'],['resources/read','读取资源'],['prompts/get','获取 Prompt']]));name=label('Tool / Prompt name or URI',input());args=label('Arguments JSON',area('{}',4));out=el('pre','执行后显示结果');$('dialogBody').append(out);$('submit').textContent='执行';$('modal').addEventListener('close',()=>{$('submit').textContent='确认'},{once:true})};

// WASI import and access are separate operator actions. No automatic model/MCP grant.
$('wasmSettings').onclick=()=>{
 if(!state)return;const available=state.executionBackends?.wazero?.available===true;
 dialog('WASI · 模块注册与授权',async()=>{
  const file=picker.files[0];if(!file||!pending)throw Error('请选择模块并确认 SHA-256');
  if(file!==pending.file)throw Error('模块已变化，请重新选择');
  await api('tools/import',{tool:{name:name.value,description:desc.value,backend:'wazero',wasm:{sha256:pending.digest,memoryMB:Number(memory.value)},args:[],inputSchema:JSON.parse(schema.value),timeoutSeconds:Number(timeout.value)},moduleBase64:pending.base64});toast('模块已登记，默认禁用；请单独授权');
 });
 $('dialogBody').append(el('p',available?'wazero Interpreter · 仅 WASI Preview 1；无宿主网络、文件挂载、环境变量。':'当前构建没有 wazero，允许登记但不能执行或启用。不会回退到 Shell。'));
 for(const tool of state.config.tools.filter(t=>t.backend==='wazero')){
  const card=el('div',null,'wasm-card');card.append(el('b',tool.name),el('small',tool.wasm.sha256));
  const fields={};for(const [key,title] of [['enabled','启用'],['allowModel','模型调用'],['exposeMcp','MCP 外显']]){const l=el('label');const c=el('input');c.type='checkbox';c.checked=!!tool[key];c.disabled=!available&&key!=='enabled';l.append(c,document.createTextNode(' '+title));card.append(l);fields[key]=c}
  card.append(btn('应用权限',async()=>{try{await api('tools/access',{name:tool.name,sha256:tool.wasm.sha256,...Object.fromEntries(Object.entries(fields).map(([k,v])=>[k,v.checked]))});$('modal').close();await refresh();toast('权限已保存')}catch(e){toast(e.message)}}));$('dialogBody').append(card);
 }
 $('dialogBody').append(el('h3','导入新模块'));let pending=null;const picker=el('input');picker.type='file';picker.accept='.wasm,application/wasm';label('WASI 文件（最大 8 MiB）',picker);const digest=el('small','未选择文件');$('dialogBody').append(digest);
 picker.onchange=async()=>{pending=null;const f=picker.files[0];if(!f)return;try{if(f.size>8*1024*1024||f.size<8)throw Error('模块尺寸无效');const b=new Uint8Array(await f.arrayBuffer());if(![0,97,115,109,1,0,0,0].every((v,i)=>b[i]===v))throw Error('不是 WebAssembly core v1');const h=Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256',b)),v=>v.toString(16).padStart(2,'0')).join('');let raw='';for(let i=0;i<b.length;i+=8192)raw+=String.fromCharCode(...b.subarray(i,i+8192));if(picker.files[0]!==f)return;pending={file:f,digest:h,base64:btoa(raw)};digest.textContent='SHA-256 '+h}catch(e){digest.textContent=e.message}};
 const name=label('工具名称',input('','my_wasi_tool')),desc=label('工具描述',input('Read stdin JSON and return output')),memory=label('线性内存上限 MiB（1–64）',input('64')),timeout=label('超时秒数（1–30）',input('30')),schema=label('工具参数 JSON Schema（经 JSON stdin 传递）',area(JSON.stringify({type:'object',properties:{text:{type:'string'}},additionalProperties:false},null,2),6));
 $('side').classList.remove('open');
};

function renderSessionList(){const list=$('sessions');list.replaceChildren();$('sessionView').classList.toggle('active',sessionView==='session');$('identityView').classList.toggle('active',sessionView==='identity');const add=s=>{let b=btn((s.busy?'◉ ':'› ')+s.title,()=>{if(s.id!==current)selectSession(s.id);$('side').classList.remove('open');refresh()});b.className=s.id===current?'active':'';b.title=(s.identityName||'Default')+' · '+s.agent;list.append(b)};if(sessionView==='session'){for(const s of state.sessions)add(s);return}const groups=new Map();for(const i of [{id:'default',name:'Default'},...(state.config.identities||[])])groups.set(i.id,{name:i.name,sessions:[]});for(const s of state.sessions){const id=s.identityId||'default';if(!groups.has(id))groups.set(id,{name:s.identityName||id,sessions:[]});groups.get(id).sessions.push(s)}for(const [id,g] of groups){const row=el('div',null,'identitygroup');row.append(el('span',g.name),btn('+',()=>{$('new').click();const selects=$('dialogBody').querySelectorAll('select');if(selects[1])selects[1].value=id}));list.append(row);for(const s of g.sessions)add(s)}}
for(const [id,value] of [['sessionView','session'],['identityView','identity']])$(id).onclick=()=>{sessionView=value;sessionStorage.setItem('keel-session-view',value);if(state)renderSessionList()};
$('profileSettings').onclick=()=>{if(!state)return;const cfg=structuredClone(state.config);let identities,workspaces;dialog('身份与工作区',async()=>{cfg.identities=JSON.parse(identities.value);cfg.workspaces=JSON.parse(workspaces.value);await api('config',cfg)});$('dialogBody').append(el('p','身份是版本化配置，不是常驻 Agent。旧会话保留创建时的提示词。工作区默认身份可省去每次手选。allowedTools 省略表示继承工具权限，空数组表示禁止全部工具。'));identities=label('Identity JSON',area(JSON.stringify(cfg.identities||[],null,2),10));$('dialogBody').append(btn('添加身份模板',()=>{let a=JSON.parse(identities.value);a.push({id:'engineer-'+(a.length+1),name:'Engineer',revision:1,instructions:'',skills:[],harness:'local'});identities.value=JSON.stringify(a,null,2)}));workspaces=label('Workspace JSON',area(JSON.stringify(cfg.workspaces||[],null,2),10));$('dialogBody').append(btn('添加工作区模板',()=>{let a=JSON.parse(workspaces.value);a.push({id:'project-'+(a.length+1),name:'Project',root:session?.cwd||'',instructions:'',defaultIdentity:'default'});workspaces.value=JSON.stringify(a,null,2)}));$('side').classList.remove('open')};
for(const [id,path,title] of [['forkSession','session/fork','派生当前会话'],['takeoverSession','session/takeover','切换当前会话身份']])$(id).onclick=()=>{if(!session||session.busy||session.agent!=='local')return;let source=session.id,i;dialog(title,async()=>{let next=await api(path,{id:source,identityId:i.value});selectSession(next.id)});$('dialogBody').append(el('p',id==='forkSession'?'复制当前完整历史到独立会话，不继承会话授权。':'保留历史并记录身份切换，重新计算权限，撤销原会话授权。'));i=label('目标身份',select([...(id==='forkSession'?[['','保留当前配置快照']]:[]),['default','Default'],...(state.config.identities||[]).map(i=>[i.id,i.name+' @'+i.revision])]));};
$('sandboxSettings').onclick=()=>{if(!state)return;const cfg=structuredClone(state.config);const policy=cfg.sandbox||{};const fields={};dialog('工具沙箱 · 权限',async()=>{cfg.sandbox={...policy,reviewRules:JSON.parse(rules.value),...Object.fromEntries(Object.entries(fields).map(([k,v])=>[k,v.checked])),allowedHosts:hosts.value.split(/[\n,]/).map(s=>s.trim()).filter(Boolean)};await api('config',cfg)});$('dialogBody').append(el('p','默认拒绝未明确注册和授权的宿主执行。全局原生开关恢复原有已注册工具的执行方式（包括原生 Shell 和任意脚本）；不会自动启用工具或对模型/MCP 外显，也不会把隔离工具降级到宿主执行。ACP/MCP 子进程另设信任开关。手动终端仍属于用户直接执行。'));
 for(const [k,t] of [['trustedNative','全局：允许原有原生执行器（受信宿主，无 OS 隔离）'],['trustedPeers','允许受信 ACP / MCP stdio 进程'],['allowRemoteMcp','允许已注册 MCP HTTP 端点（远程副作用不受本机沙箱控制）'],['shadowReview','文件评审 · 向本机 HTTP 回环模型发送相对路径及上次评审以来的用户和助手消息。无规则时仅供参考。'],['programmaticToolCalling','启用 run_program · 本地串联工具（最多 16 次，开启受信原生执行后可调用已授权的宿主命令）'],['fileTools','启用文件代理（Linux openat2 / Android SAF，后端不可用时拒绝）'],['networkTools','启用受限 HTTPS GET 工具']]){const l=el('label');const c=el('input');c.type='checkbox';c.checked=!!policy[k];fields[k]=c;l.append(c,document.createTextNode(' '+t));$('dialogBody').append(l)}const rules=label('一次批准规则 JSON（空数组仅观察）',area(JSON.stringify(policy.reviewRules||[],null,2),6));$('dialogBody').append(el('small','仅限当前用户明确提及路径、低风险、明确授权、参数正确。各维度须分别达标。示例 '+JSON.stringify({workspace:'project',identity:'default',operation:'workspace_read',path:'docs/guide.md',minimum:{safety:0.98,explicitAuthorization:0.95,correctness:0.95}})));const hosts=label('HTTPS 域名白名单（精确主机名）',area((policy.allowedHosts||[]).join('\n'),3));const probe=el('p');$('dialogBody').append(el('h3','实际后端'),btn('检测 Linux 隔离启动',async()=>{probe.textContent='检测中…';try{const v=await api('sandbox/probe',{});probe.textContent=({unsupported:'未安装或平台不支持',busy:'已有检测正在运行',failed:'隔离启动失败，未回退至原生执行',started:'隔离进程启动成功，仅验证本次启动'})[v.status]||'未知'}catch(e){probe.textContent=e.message}}),probe,el('pre',JSON.stringify(state.executionBackends,null,2)),el('h3','当前授权'));for(const g of state.grants||[]){const d=el('div',null,'wasm-card');d.append(el('b',g.operation+' · '+g.scope),el('small',g.root+'/'+g.path+(g.recursive?'/**':'')+' · '+g.channel+' · '+g.expires),btn('撤销',async()=>{try{await api('grants/revoke',{id:g.id});$('modal').close();await refresh()}catch(e){toast(e.message)}}));$('dialogBody').append(d)}if(!(state.grants||[]).length)$('dialogBody').append(el('p','暂无可见授权'));$('dialogBody').append(el('h3','审计（最近记录）'));for(const e of (state.sandboxAudit||[]).slice(-20).reverse())$('dialogBody').append(el('small',e.at+' · '+e.tool+' · '+e.decision+' · '+e.backend+(e.review?' · '+JSON.stringify(e.review):'')));$('side').classList.remove('open')};
