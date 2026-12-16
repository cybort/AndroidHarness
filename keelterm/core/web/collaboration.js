'use strict';
// Manual operator UI only. Message text is rendered as text, never HTML.
// A queued prompt is not a user message and is never auto-submitted in C1.
$('collaboration').onclick=async()=>{
 try{
  const rooms=await api('collaboration/rooms');
  let chosen=select([['','选择协作房间'],...rooms.filter(r=>r.available).map(r=>[r.id,r.id])]);
  dialog('协作 · Rooms / Inbox',async()=>{if(!chosen.value)throw Error('请选择房间');await openCollaboration(chosen.value);return false});
  label('房间',chosen);
  for(const r of rooms.filter(r=>!r.available)){ $('dialogBody').append(el('p',r.id+' · 已停用：'+r.error));if(r.error==='room paused')$('dialogBody').append(btn('恢复 '+r.id,async()=>{try{await api('collaboration/pause',{room:r.id,paused:false});toast('已恢复');$('modal').close();$('collaboration').click()}catch(e){toast(e.message)}}))}
  for(const r of rooms.filter(r=>!r.available)) $('dialogBody').append(btn('归档 '+r.id,()=>archiveCollaboration(r.id)));
  $('dialogBody').append(btn('新建房间 JSON',()=>newCollaboration()));
 }catch(e){toast(e.message)}
};
async function archiveCollaboration(room){
 if(!confirm('归档会释放房间名额，保留历史文件，并撤销待派发请求和外部凭据。确认？'))return;
 try{await api('collaboration/archive',{room});$('modal').close();toast('房间已归档');$('collaboration').click()}catch(e){toast(e.message)}
}
function newCollaboration(){
 let editor;
 dialog('新建协作房间',async()=>{await api('collaboration/create',JSON.parse(editor.value));toast('房间已创建')});
 const ws=session?.profile?.workspace?.id||'';
 const members=(state?.sessions||[]).filter(s=>s.workspaceId===ws&&ws).slice(0,4);
 const participants=members.map((s,i)=>({id:'agent'+(i+1),sessionId:s.id,canCreateTask:i===0}));
 const links=participants.slice(1).flatMap(p=>[{from:participants[0].id,to:p.id,kinds:['message','prompt']},{from:p.id,to:participants[0].id,kinds:['message']}]);
 $('dialogBody').append(el('p','参与者必须绑定同一已注册工作区中的实际会话。配置仅由用户保存。'));
 editor=label('房间定义',area(JSON.stringify({version:1,id:'room-'+Date.now(),workspaceId:ws,participants,links,maxMessages:128,maxTasks:32,maxPromptIntents:12},null,2),18));
}
async function openCollaboration(room,after=0){
 const sid=current;
 if(!sid)throw Error('请先选择参与者会话');
 const v=await api('collaboration/view?room='+encodeURIComponent(room)+'&session='+encodeURIComponent(sid)+'&after='+after);
 const submit=async(operation)=>{try{await api('collaboration/operation',{room,session:sid,operation});await openCollaboration(room,after)}catch(e){toast(e.message)}};
 let to,kind,body,delivery,taskID,taskRevision;
 dialog('协作 · '+room+' / '+v.participant,async()=>{await api('collaboration/operation',{room,session:sid,operation:{kind:'send',message:{id:crypto.randomUUID(),to:to.value,kind:kind.value,delivery:delivery.value,content:body.value,taskId:taskID.value,taskRevision:Number(taskRevision.value)||0}}});await openCollaboration(room,after);return false});
 $('submit').textContent='记录消息';
 $('dialogBody').append(el('p','Message 仅写入 Inbox。Prompt / Delegate 可手动调度；Immediate 仅在明确授权的路由上尝试立即启动独立推理，忙时保留队列。'));
 $('dialogBody').append(btn('刷新房间',()=>openCollaboration(room,after).catch(e=>toast(e.message))),btn('暂停房间',async()=>{if(!confirm('暂停会取消本房间的活动调度并撤销外部凭据，不删除历史。确认？'))return;try{await api('collaboration/pause',{room,paused:true});$('modal').close();toast('房间已暂停')}catch(e){toast(e.message)}}));
 const routes=v.definition.links.filter(l=>l.from===v.participant);
 to=label('接收者',select(routes.map(l=>[l.to,l.to])));
 kind=label('类型',select([]));
 function kinds(){kind.replaceChildren(...select((routes.find(l=>l.to===to.value)?.kinds||[]).map(k=>[k,k])).children)}
 to.onchange=kinds;kinds();delivery=label('派发方式',select([['queued','Queued / 手动确认'],['immediate','Immediate / 已授权边'] ]));body=label('消息',area('',4));taskID=label('关联任务 ID（Handoff 必填）',input(''));taskRevision=label('任务 revision（Handoff 必填）',input('0'));
 const own=v.definition.participants.find(p=>p.id===v.participant);
 if(own?.allowMcp||own?.allowA2a){
  const protocol=select([...(own.allowMcp?[['mcp','MCP']]:[]),...(own.allowA2a?[['a2a','A2A (preview)']]:[])]);
  const target=select([['','仅 MCP'],...routes.filter(l=>l.kinds.includes('prompt')).map(l=>[l.to,l.to])]);
  const immediate=el('input');immediate.type='checkbox';
  $('dialogBody').append(el('h3','外部协作凭据 · 30 分钟'),protocol,target,el('p','A2A 可选立即派发（MCP 必须留空目标）'),immediate,btn('签发一次显示的 Bearer Token',async()=>{try{const p=await api('collaboration/scope/issue',{room,session:sid,protocol:protocol.value,target:protocol.value==='a2a'?target.value:'',immediate:protocol.value==='a2a'&&immediate.checked});const out=area(JSON.stringify(p,null,2),6);out.readOnly=true;$('dialogBody').append(out,btn('撤销此凭据',async()=>{await api('collaboration/scope/revoke',{id:p.id});out.value='已撤销'}))}catch(e){toast(e.message)}}));
 }
 $('dialogBody').append(btn('管理外部凭据',async()=>{try{const rows=await api('collaboration/scopes');for(const p of rows.filter(x=>x.room===room&&x.session===sid))$('dialogBody').append(el('p',p.protocol+' · '+p.id+' · '+p.expires),btn('撤销 '+p.id.slice(0,8),async()=>{await api('collaboration/scope/revoke',{id:p.id});toast('已撤销')}))}catch(e){toast(e.message)}}));
 $('dialogBody').append(el('h3','Inbox'));
 for(const m of v.inbox){let d=el('div');d.append(el('b',m.from+' · '+m.kind+' · #'+m.sequence),el('pre',m.content));if(['prompt','delegate'].includes(m.kind)&&!(v.runs||[]).some(r=>r.messageId===m.id))d.append(btn('确认独立推理',()=>submit({kind:'dispatch',taskId:m.id})));if(['prompt','delegate'].includes(m.kind)&&!(v.runs||[]).some(r=>r.messageId===m.id)&&session?.agent!=='local')d.append(btn('受信 ACP 派发',()=>{if(confirm('外部 ACP 将使用其自身工具权限；KeelTerm 无法保证其内部沙箱。确认发送？'))submit({kind:'dispatch_acp',taskId:m.id})}));if(m.kind==='prompt')d.append(btn('复制到输入框（不发送）',()=>{if(current!==sid){toast('当前会话已切换');return} $('prompt').value='[来自协作参与者 '+m.from+' 的请求，用户需确认]\\n'+m.content;$('modal').close()}));$('dialogBody').append(d)}
 if(v.inbox.length===128)$('dialogBody').append(btn('下一页',()=>openCollaboration(room,v.inbox.at(-1).sequence).catch(e=>toast(e.message))));
 $('dialogBody').append(el('h3','协作执行记录'));for(const r of v.runs||[]){const d=el('div');d.append(el('b',r.messageId+' · '+r.state),el('pre',r.result||''));if(r.state==='reserved')d.append(btn('取消执行',()=>submit({kind:'cancel_run',taskId:r.messageId})));$('dialogBody').append(d)}
 $('dialogBody').append(el('h3','DAG 编排'));for(const w of (v.definition.workflows||[]).filter(w=>w.initiator===v.participant)){let i=area('',2);$('dialogBody').append(el('b',w.id+' · '+(w.template||'DAG')+' · '+(w.nodes.length*(w.rounds||1))+' 节点'),i,btn('启动已配置工作流',()=>submit({kind:'workflow',workflowId:w.id,taskId:crypto.randomUUID(),result:i.value})))}for(const w of v.workflowRuns||[]){const d=el('div');d.append(el('b',w.id+' · '+w.state),el('pre',w.result||''));if(w.state==='reserved')d.append(btn('取消工作流',()=>submit({kind:'cancel_workflow',taskId:w.id})));$('dialogBody').append(d)}
 $('dialogBody').append(el('h3','Handoff · 任务接管'));for(const h of v.handoffs||[]){const d=el('div');d.append(el('b',h.taskId+' · '+h.from+' → '+h.to+' · '+h.state));if(h.state==='offered'&&h.to===v.participant){d.append(btn('接受任务',()=>submit({kind:'handoff_accept',taskId:h.messageId,revision:h.revision})),btn('拒绝任务',()=>submit({kind:'handoff_reject',taskId:h.messageId,revision:h.revision})))}$('dialogBody').append(d)}
 $('dialogBody').append(el('h3','Taskboard'));
 for(const t of v.tasks){let d=el('div');d.append(el('b',t.title+' · '+t.state),el('p',t.id+' · '+(t.owner||'未认领')+' · rev '+t.revision));if(t.result)d.append(el('pre',t.result));if(t.leaseUntil)d.append(el('p','租约至 '+new Date(t.leaseUntil*1000).toLocaleString()));if(t.state==='claimed'&&t.leaseUntil&&t.leaseUntil*1000<=Date.now())d.append(btn('标记过期（不重跑）',()=>submit({kind:'expire',taskId:t.id,revision:t.revision})));if(['interrupted','failed','cancelled'].includes(t.state)&&t.createdBy===v.participant)d.append(btn('人工核查后重新入队',()=>{if(confirm('确认已核查先前执行的副作用？'))submit({kind:'requeue',taskId:t.id,revision:t.revision})}));if(['ready','claimed'].includes(t.state)&&(t.owner===v.participant||t.createdBy===v.participant))d.append(btn('取消任务',()=>submit({kind:'cancel_task',taskId:t.id,revision:t.revision})));if(t.state==='ready'&&t.eligible.includes(v.participant))d.append(btn('认领',()=>submit({kind:'claim',taskId:t.id,revision:t.revision})));if(t.state==='claimed'&&t.owner===v.participant){let result=area('',2);d.append(btn('续租',()=>submit({kind:'renew',taskId:t.id,revision:t.revision})),btn('释放',()=>submit({kind:'release',taskId:t.id,revision:t.revision})),result,btn('完成（自报）',()=>submit({kind:'finish',taskId:t.id,revision:t.revision,success:true,result:result.value})),btn('失败',()=>submit({kind:'finish',taskId:t.id,revision:t.revision,success:false,result:result.value})))}$('dialogBody').append(d)}
 if(v.definition.participants.find(p=>p.id===v.participant)?.canCreateTask){$('dialogBody').append(btn('新建任务',()=>{let editor;dialog('新建任务',async()=>{await api('collaboration/operation',{room,session:sid,operation:{kind:'create',task:JSON.parse(editor.value)}});await openCollaboration(room,after);return false});editor=label('任务定义',area(JSON.stringify({id:'task-'+Date.now(),title:'',eligible:[v.participant],dependsOn:[]},null,2),8))}))}
}
