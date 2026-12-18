'use strict';
$('schedules').onclick=async()=>{
 const sid=current;
 if(!sid||session?.agent!=='local')return toast('请先选择本地会话');
 $('side').classList.remove('open');
 const request=(action,job,spec)=>api('schedule',{id:sid,action,job,spec,approveProbe:action==='create'&&approve.checked});
 const renderJobs=async()=>{
  const jobs=await request('list');
  list.replaceChildren();
  for(const j of Object.values(jobs||{})){
   const card=el('div',null,'wasm-card');
   card.append(el('b',j.spec.prompt),el('small',j.last+' · '+j.runs+' 次检查 / '+j.calls+' 次模型请求'),el('small',j.paused?'已暂停':'下次 '+new Date(j.next*1000).toLocaleString()));
   const action=(name,key)=>btn(name,async()=>{try{await request(key,j.id);await renderJobs()}catch(e){toast(e.message)}});
   card.append(action(j.paused?'恢复':'暂停并取消',j.paused?'resume':'pause'));
   if(!j.paused&&!j.run)card.append(action('立即检查','now'));
   if(j.paused)card.append(action('删除','remove'));
   list.append(card);
  }
 };
 dialog('定时任务 · '+session.title,async()=>{
  const spec=JSON.parse(editor.value);
  if(spec.probe&&!approve.checked)throw Error('请确认允许此任务定期读取指定来源并向模型提交选定字段');
  await request('create',null,spec);await renderJobs();return false;
 });
 $('submit').textContent='创建任务';
 const list=el('div');
 $('dialogBody').append(list,btn('刷新状态',()=>renderJobs().catch(e=>toast(e.message))),el('p','服务运行时按间隔检查。独立上下文，只允许 context_commit。仅有意义的报告会写入会话。'));
 const editor=label('任务配置 JSON · 间隔至少 10 秒',area(JSON.stringify({seconds:300,prompt:'没有新进展时调用 context_commit 选择 discard。'},null,2),8));
 const approve=el('input');approve.type='checkbox';
 const note=el('label');note.append(approve,document.createTextNode(' 允许此任务定期读取指定来源，并把选定字段交给模型。修改配置后需重新确认。'));
 editor.oninput=()=>approve.checked=false;
 $('dialogBody').append(btn('载入 HTTPS 条件示例',()=>{approve.checked=false;editor.value=JSON.stringify({seconds:300,prompt:'完成后简报结果',probe:{tool:'sandbox_https_get',url:'https://example.org/status',fields:['status','conclusion']},condition:{op:'eq',field:'status',value:'completed'}},null,2)}),note);
 try{await renderJobs()}catch(e){toast(e.message)}
};
