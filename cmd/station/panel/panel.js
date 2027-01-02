"use strict";
const $ = id => document.getElementById(id);
const dialog = $("dialog"), content = $("content");
const roles = {work:"工作区", comm:"通讯区"};
const states = {running:"运行中", stopped:"已停止", destroyed:"已拆除", failed:"失败", allocating:"已预留"};
const failures = {
  BUSY:"该分区正在执行操作，请稍后重试。创建通讯区时可能正在等待会话配对。",
  STORE_FAILED:"本地记录写入失败，面板已停止接受操作。请检查存储目录并重启程序。",
  STORE_FULL:"本地会话记录已到容量上限，本次操作未执行。请保留原目录并换用新目录。",
  STORE_INPUT:"本次输入不适合写入本地会话记录，请改用不含敏感字段的合成数据。",
  STALE_ALLOCATION:"当前通讯区已重新创建。请关闭窗口并刷新面板，再次选择测试图片。",
  STALE_TARGET:"目标工作区已拆除或重新分配，请重新选择工作区。",
  STALE_STATION:"这台电脑的配属或设置已更改。请重新读取，核对后再操作。",
  STALE_ACTIVITY:"这台电脑的任务数有变化。请重新读取后再操作。",
  STALE_ROUTE:"当前通讯区或算力站已改变。请刷新面板，核对配属与任务后再操作。",
  OCR_INPUT:"请核对识别请求和群聊选项。",
  OCR_IMAGE:"无法读取图片，请选择 2 MiB 以内的静态 PNG。",
  OCR_LAYOUT:"图片与当前窗口不匹配，请检查尺寸和五点布局。",
  OCR_NO_TITLE:"未识别到会话标题，请核对标题点及图片清晰度。",
  OCR_FAILED:"本机识别未完成，请重试或导入文字 JSON。",
  OCR_UNAVAILABLE:"本机识别进程未就绪，仍可导入文字 JSON。",
  ORCA_OLD:"此版本只支持查看启动配对信息。",
  BAD_REQUEST:"参数不符合要求，请核对名称和数值。",
  PRECONDITION:"当前条件不满足，请核对两个分区的状态、内存和可用名额。",
  NO_RESOURCE:"没有空闲编号、端口或内存。",
  NOT_FOUND:"没有找到该工作区。", STEP_FAILED:"操作未完成，请刷新后检查工作区。"
};
let items = [], selected = {}, kind = "all", busy = false, noticeTimer;
const get = id => items.find(x => x.id === id);
const node = (tag, cls, ...children) => {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  e.append(...children);
  return e;
};
const small = text => node("small", "", text);
const spacer = () => node("div", "spacer");
const line = (...children) => node("div", "line", ...children);
const hint = text => node("p", "hint", text);
const button = (text, fn, cls="") => {
  const el=node("button",cls,text);
  el.type="button";
  el.onclick=fn;
  return el;
};
function icon(role){
  const e=node("span","icon "+role);
  const svg=document.createElementNS("http://www.w3.org/2000/svg","svg");
  svg.setAttribute("viewBox","0 0 24 24");
  svg.setAttribute("aria-hidden","true");
  const path=document.createElementNS(svg.namespaceURI,"path");
  path.setAttribute("d",role==="comm"?
    "M6 17c-2-1-3-3-3-6 0-5 4-8 9-8 6 0 9 4 9 8s-3 8-9 8c-1 0-2 0-3-.4L5 21l1-4ZM8 11h.2m3.6 0h.2m3.6 0h.2":
    "M5 4h14a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2ZM8 21h8m-4-4v4");
  for(const [k,v] of Object.entries({stroke:"currentColor","stroke-width":"1.8","stroke-linecap":"round","stroke-linejoin":"round",fill:"none"})) path.setAttribute(k,v);
  svg.append(path);
  e.append(svg);
  return e;
}
function notify(text){
  clearTimeout(noticeTimer);
  $("notice").textContent=text;
  $("notice").hidden=false;
  noticeTimer=setTimeout(()=>{$("notice").hidden=true},3500);
}
async function request(path,body,commID,allocation,targetAllocation,station){
  const screen=/^\/api\/workspaces\/(ws[0-9]{2,3})\/stations\/([123])\/(state|settings|connection)$/.exec(path);
  const online=path==="/lab/event"&&body?.op==="stations"&&body.slot!==undefined;
  const editing=screen&&body!==undefined||online;
  const stale=()=>Object.assign(Error(failures.STALE_STATION),{code:"STALE_STATION"});
  // Only the form that displayed this station may write. Never fall back
  // to the older unmarked POST after a partial, cached or late response.
  if(editing&&(!station?.edit||station.id!==(online?body.id:screen[1])||
      station.slot!==(online?body.slot:Number(screen[2])))||!editing&&station)throw stale();
  const listRead=path==="/api/workspaces"&&body===undefined?++targetRead:0;
  // Older HTTP clients may send a bare draft. This page must never lose
  // the precondition for a choice it showed to the user.
  if(path==="/api/workspaces"&&body?.role==="comm"&&!targetAllocation)
    throw Object.assign(Error(failures.STALE_TARGET),{code:"STALE_TARGET"});
  const pinStation=path==="/lab/event"&&selected.slot&&
    (["compute","jobs","wait"].includes(body?.op)||body?.op==="message"&&body.message?.sender);
  const res=await fetch(path,{method:body===undefined?"GET":"POST",
    headers:{"X-Local-Panel":"1","Content-Type":"application/json",...(commID?{"X-Local-Comm":commID}:{}),
      ...(station?{"X-Local-Station-Edit":station.edit,"X-Local-Station-Activity":station.activity}:{}),
      ...(pinStation?{"X-Local-Station":String(selected.slot)}:{}),
      ...(targetAllocation?{"X-Local-Target-Allocation":targetAllocation}:{}),
      ...(allocation!==undefined?{"X-Local-Allocation":allocation}:{})},
    body:body===undefined?undefined:JSON.stringify(body)});
  const data=await res.json();
  if(path==="/lab/download"&&!res.ok&&data.error?.code==="PRECONDITION")
    throw Error("这份回执已确认、已过期或当前联系人无权领取。请刷新后核对。");
  if(!res.ok)throw Object.assign(Error(failures[data.error?.code]||"无法完成操作，请检查本地服务。"),{code:data.error?.code});
  if(screen&&body===undefined){
    const edit=res.headers.get("X-Local-Station-Edit");
    const activity=res.headers.get("X-Local-Station-Activity");
    if(data?.id!==screen[1]||data.slot!==Number(screen[2])||!/^[A-Z2-7]{26}$/.test(edit||"")||
       !/^(?:unknown|[0-9]{1,6},[0-9]{1,6},[0-9]{1,6})$/.test(activity||""))throw stale();
    Object.defineProperties(data,{edit:{value:edit},activity:{value:activity}});
  }
  if(listRead){
    for(const rec of data)if(rec.role==="work")
      Object.defineProperty(rec,"targetAllocation",{value:res.headers.get("X-Local-Target-Allocation-"+rec.id)});
    if(listRead===targetRead)latestTargets=commTargets(data);
  }
  if(path==="/lab/event"&&body.op==="status")data.allocation=res.headers.get("X-Local-Allocation");
  return data;
}
function eventCall(op,payload={}){
  // Bind every step of a workflow to the communication zone on this page.
  const pinned=selected.comm&&!["status","stations","use-comm"].includes(op);
  return request("/lab/event",{op,...payload},pinned?selected.comm:undefined,
    pinned?selected.allocation:undefined);
}
const change = (rec,path,body={})=>request("/api/workspaces/"+rec.id+"/"+path,body);
async function run(work){
  if(busy)return;
  busy=true;
  content.querySelector(".warning")?.remove();
  try{await work()}
  catch(e){
    const msg=e instanceof TypeError?"连接中断，请检查本机程序。":e.message;
    if(dialog.open){
      if(e.feedback?.isConnected){
        e.feedback.scrollIntoView({block:"nearest"});
        return;
      }
      const warning=node("p","warning",msg);
      warning.setAttribute("role","alert");
      content.prepend(warning);
      warning.scrollIntoView({block:"nearest"});
    }else notify(msg);
  }finally{busy=false}
}
async function update(work,after){
  return run(async()=>{
    await work();
    dialog.close();
    await refresh();
    if(after)after();else notify("已更新");
  });
}
function show(title,...children){
  $("dlgtitle").textContent=title;
  content.replaceChildren(...children);
  if(!dialog.open)dialog.showModal();
  dialog.scrollTop=0;
}
function field(label,type,value,options){
  const el=document.createElement(type==="select"?"select":type==="textarea"?"textarea":"input");
  if(el.tagName==="INPUT")el.type=type;
  if(options)for(const [k,v] of options)el.add(new Option(v,k));
  el.value=value;
  return {el,box:node("label","",label,el)};
}
function form(label,save,...fields){
  const submit=node("button","primary",label);
  const f=node("form","",...fields,line(spacer(),button("取消",()=>dialog.close()),submit));
  f.onsubmit=e=>{e.preventDefault();update(save)};
  return f;
}
const resourceFields = rec => {
  const c=hostCapacity,b=resourceBudget(c);
  if(!b){
    const reason="无法读取主机资源，请刷新后再调整。";
    return {box:hint(rec?reason:"无法读取主机资源，创建时由本地服务应用默认值。"),
      setRole(){},read(){if(rec)throw Error(reason);return {}}};
  }
  // Keep exact MiB in the controls. The rounded summary is display-only.
  const cpu=field("CPU 核数","number",rec?.cpus??"");
  const mem=field("内存 (MiB)","number",rec?.memoryMB??"");
  const maxCPU=Math.min(b.cores,1024), maxMB=Math.min(b.allocatable,16*1024*1024);
  const minMB=Math.max(1024,b.minimum);
  Object.assign(cpu.el,{min:1,max:maxCPU,step:1,required:true});
  Object.assign(mem.el,{min:minMB,max:maxMB,step:1,required:true});
  const info=hint(""), notice=node("p","resource-notice");
  notice.id="resource-notice";
  notice.setAttribute("aria-live","polite");
  for(const el of [cpu.el,mem.el])el.setAttribute("aria-describedby",notice.id);
  let comm=rec?.role==="comm";
  function check(){
    const cpus=Number(cpu.el.value), mb=Number(mem.el.value);
    let error="",advice="";
    if(maxMB<minMB)error="可分配内存低于最低要求 "+minMB+" MiB。";
    else if(!Number.isInteger(cpus)||cpus<1||cpus>maxCPU)error="核数要填 1 到 "+maxCPU+" 之间的整数。";
    else if(!Number.isInteger(mb)||mb<minMB||mb>maxMB)error="内存要填 "+minMB+" 到 "+maxMB+" 之间的整数，单位为 MiB。";
    else if(comm&&!rec){
      const need=Math.floor(mb*5/6)+512;
      if(limitReached(c.sharedRunning,c.maxShared))error="已达到通讯区同时运行上限。";
      else if(knownCapacity(c.memAvailableMB)&&c.memAvailableMB<need)
        error="启动通讯区需要 "+need+" MiB，现在可用 "+c.memAvailableMB+" MiB。请调低内存上限或先停止其他分区。";
    }else if(!comm){
      if(mb>b.remaining)advice="工作区内存只剩 "+b.remaining+" MiB。";
      else if(!rec&&limitReached(c.running,c.maxRunning))advice="已达到工作区同时运行上限。";
      if(advice)advice+=rec?"启动前请先停止其他工作区。":"仍可创建，建好后先不启动。";
    }
    notice.textContent=error||advice;
    notice.className="resource-notice"+(error?" invalid":"");
    notice.hidden=!notice.textContent;
    return error;
  }
  function preset(cpus,memoryMB){
    cpu.el.value=String(Math.min(cpus,maxCPU));
    mem.el.value=String(Math.min(memoryMB,maxMB));
    check();
  }
  const reset=button("默认",()=>preset(b.defaultCpus,b.defaultMB));
  const whole=button("用满整机",()=>preset(maxCPU,maxMB));
  function setRole(role){
    comm=role==="comm";
    whole.hidden=comm;
    info.textContent=comm?
      "通讯区的内存上限不占工作区额度。工作区还可分配 "+b.remaining+" MiB。":
      "整机 "+b.cores+" 核，可分配 "+b.allocatable+" MiB，工作区已占 "+b.committed+" MiB，剩余 "+b.remaining+" MiB。";
    if(rec)check();
    else if(comm)preset(1,3072);
    else preset(b.defaultCpus,b.defaultMB);
  }
  cpu.el.oninput=mem.el.oninput=check;
  if(rec)setRole(rec.role);
  return {box:node("div","resource-host",info,node("div","pair",cpu.box,mem.box),
    node("div","line",reset,whole),notice),setRole,read(){
      const error=check();
      if(error)throw Object.assign(Error(error),{feedback:notice});
      return {cpus:Number(cpu.el.value),memoryMB:Number(mem.el.value)};
    }};
};

let hostCapacity;
const knownCapacity=n=>Number.isFinite(n)&&n>=0;
const limitReached=(running,max)=>knownCapacity(running)&&knownCapacity(max)&&running>=max;
function resourceBudget(c){
  if(!Number.isInteger(c?.cpuCores)||c.cpuCores<1||!knownCapacity(c.memAllocatableMB)||!knownCapacity(c.memCommittedMB))
    return null;
  return {cores:c.cpuCores,allocatable:c.memAllocatableMB,committed:c.memCommittedMB,
    remaining:Math.max(0,c.memAllocatableMB-c.memCommittedMB),
    defaultCpus:knownCapacity(c.defaultCpus)?c.defaultCpus:2,
    defaultMB:knownCapacity(c.defaultMemoryMB)?c.defaultMemoryMB:3072,
    minimum:knownCapacity(c.minMemoryMB)?c.minMemoryMB:1024};
}

function panelChannels(features){
  // Older snapshots omit these flags. An explicit "off" overrides both lists.
  const enabled=value=>value===undefined||value===true;
  const comm=enabled(features?.comm);
  const direct=comm&&enabled(features?.private),group=comm&&enabled(features?.group);
  const note=!comm?"本机未启用通讯区。":!direct?"通讯区仅启用群聊。":!group?"通讯区仅启用私聊。":"";
  return {comm,direct,group,note};
}
let hostChannels=panelChannels();
function channelView(rec){
  if(rec.role!=="comm")return rec;
  // Keep inactive records only for an unchanged round trip through the
  // complete-roster API. They are not eligible demo recipients.
  const view={...rec,channels:hostChannels};
  if(!hostChannels.direct){
    view.savedContacts=rec.contacts;
    view.contact=null;
    view.contacts=[];
  }
  if(!hostChannels.group){
    view.savedGroups=rec.groups;
    view.groups=[];
  }
  return view;
}
// Polling refreshes just the choices for new drafts, not the editable
// inventory. A late response must not revive a choice rejected by a POST.
let targetRead=0,latestTargets;
function commTargets(list){
  return list.filter(x=>x.role==="work"&&x.state!=="destroyed"&&x.state!=="destroying")
    .map(x=>[x.id,x.name?x.name+" · "+x.id:x.id,x.targetAllocation]);
}
function create(role){
  const channels=hostChannels;
  if(role==="comm"&&!channels.comm)return show("创建通讯区",hint(channels.note));
  let targets=latestTargets??commTargets(items), lost="";
  const choices=()=>[["",targets.length?"请选择工作区":"还没有工作区"],...targets];
  const type=field("类型","select",role||"work",Object.entries(roles).filter(([k])=>k==="work"||channels.comm));
  type.box.hidden=!channels.comm;
  const name=field("显示名","text","");
  name.el.required=true;
  name.el.maxLength=40;
  name.el.placeholder="中文、英文、数字、空格、下划线或短横线";
  const target=field("连接到工作区","select","",choices());
  const problem=hint("");
  problem.id="comm-target-hint";
  problem.setAttribute("aria-live","polite");
  target.el.setAttribute("aria-describedby",problem.id);
  const contact=field("微信联系人备注名","text","主控");
  const auto=field("自动配对会话通道","checkbox","");
  auto.el.checked=true;
  auto.box.className="line";
  const resources=resourceFields();
  const region=regionControls();
  const settings=node("details","region-choice",node("summary","","区域与桌面设置（可选）"),region.box);
  const comm=node("div","stack",target.box,problem,
    channels.direct?contact.box:hint("本机仅启用群聊。建好后在通讯区的微信名单中配置群聊。"),
    auto.box,hint("配对后可传递消息。文件通道需在详情里单独开启。"));
  const f=form("确认创建",async()=>{
    if(targetProblem())throw Object.assign(Error(problem.textContent),{feedback:problem});
    const q={role:type.el.value,name:name.el.value,...resources.read()};
    if(q.role==="comm"){
      if(!channels.comm||!hostChannels.comm||channels.direct!==hostChannels.direct)
        throw Error("通讯区配置已变化，请刷新后重新创建。");
      q.target=target.el.value;
      if(channels.direct)q.contact=contact.el.value;
      q.orcalink=auto.el.checked;
    }
    const identity=region.read(true);
    if(Object.keys(identity).length)q.identity=identity;
    const pin=q.role==="comm"?targets.find(([id])=>id===q.target)?.[2]:undefined;
    let item;
    try{item=await request("/api/workspaces",q,undefined,undefined,pin)}
    catch(e){
      if(e.code!=="STALE_TARGET")throw e;
      // Keep the draft. Remove the stale option even if the follow-up
      // read fails, then require a fresh, explicit choice.
      lost=q.target;
      latestTargets=targets.filter(([id])=>id!==lost);
      setTargets(latestTargets);
      try{f.syncCommTargets(await request("/api/workspaces"))}catch{/* normal polling retries */}
      if(!target.el.disabled)target.el.focus();
      throw Object.assign(e,{feedback:problem});
    }
    kind="all";
    $("events").replaceChildren(node("li","",item.id+" 已完成准备，"+states[item.state]));
  },type.box,name.box,comm,resources.box,settings,hint("在本进程内分配编号和资源。不会安装真实软件。"));
  const submit=f.querySelector?.(".primary");
  function targetProblem(){
    const on=type.el.value==="comm";
    const choice=targets.find(([id])=>id===target.el.value);
    const valid=!!choice&&choice[2]!==null;
    if(!valid&&target.el.value){
      lost=target.el.value;
      target.el.value="";
    }
    const message=!on||valid?"":choice?"无法核对工作区的分配，请刷新后重试。":
      lost?"原来选择的 "+lost+" 已被移除或重新分配，请重新选择工作区。":
      targets.length?"请选择通讯区要连接的工作区。":"请先创建工作区，再创建通讯区。";
    problem.textContent=message;
    problem.hidden=!message;
    target.el.disabled=!on||!targets.length;
    target.el.setAttribute("aria-invalid",String(on&&!!lost&&!valid));
    if(submit)submit.disabled=!!message;
    return message;
  }
  target.el.onchange=()=>{
    if(target.el.value)lost="";
    targetProblem();
  };
  function setTargets(next){
    if(next.length===targets.length&&next.every(([id,name,pin],i)=>
      id===targets[i][0]&&name===targets[i][1]&&pin===targets[i][2]))return;
    const chosen=target.el.value;
    const before=targets.find(([id])=>id===chosen);
    if(chosen&&(!before||!next.some(([id,,pin])=>id===chosen&&pin===before[2])))lost=chosen;
    targets=next;
    target.el.replaceChildren(...choices().map(([id,label])=>new Option(label,id)));
    target.el.value=lost?"":chosen;
    targetProblem();
  }
  f.syncCommTargets=list=>setTargets(latestTargets??commTargets(list));
  type.el.onchange=()=>{
    const on=type.el.value==="comm";
    resources.setRole(type.el.value);
    comm.hidden=!on;
    target.el.required=on;
    contact.el.required=on&&channels.direct;
    $("dlgtitle").textContent="创建"+roles[type.el.value];
    if(on&&!lost&&!target.el.value&&targets.length===1)target.el.value=targets[0][0];
    targetProblem();
  };
  show("",f);
  type.el.onchange();
  name.el.focus();
}
function remove(rec){
  const typed=field("输入显示名确认","text","");
  const del=field("同时放弃目录并释放编号","checkbox","");
  del.box.className="line";
  del.el.checked=rec.state==="destroyed";
  del.el.disabled=del.el.checked;
  show("拆除"+roles[rec.role],form("确认拆除",()=>{
    if(typed.el.value!==rec.name)throw Error("显示名不匹配。");
    return change(rec,"destroy",{name:typed.el.value,deleteHome:del.el.checked});
  },hint("即将拆除测试记录「"+rec.name+"」。现有配对和待处理消息将被清除。保留目录会占用原编号。"),typed.box,del.box));
}
function contacts(rec){
  const direct=rec.channels?.direct!==false, roomsEnabled=rec.channels?.group!==false;
  if(!direct&&!roomsEnabled)return show("微信名单",hint("当前主机未启用微信聊天渠道，已有名单保持不变。"));
  const efforts={
    claude:["low","medium","high","xhigh","max"],
    codex:["minimal","low","medium","high","xhigh","max","ultra"]
  };
  const editor=node("form","wx-roster");
  editor.noValidate=true;
  editor.autocomplete="off";
  const state=small("保存会替换这份名单。移除联系人或成员会取消对应的待交付记录。");
  const error=node("p","wx-roster-error");
  error.id="wx-roster-error";
  error.setAttribute("role","alert");
  let invalid=null,serial=0;
  function clearError(){
    if(invalid)invalid.removeAttribute("aria-invalid");
    invalid=null;
    error.textContent="";
  }
  function changed(){
    clearError();
    state.textContent="修改未保存。移除联系人或成员会取消对应的待交付记录。";
  }
  function fail(el,message){
    invalid=el;
    error.textContent=message;
    el.setAttribute("aria-invalid","true");
    el.setAttribute("aria-errormessage",error.id);
    el.focus();
    return false;
  }
  function checkName(text,el,what,unique){
    if(!text||text.trim()!==text||[...text].length>32||/[\x00-\x1F\x7F/\\()（）\[\]【】]/u.test(text))
      return fail(el,what+"需填 1 至 32 个字，首尾不能有空格，也不能包含括号、斜杠或控制字符。");
    if(unique){
      const key=text.toLowerCase();
      if(unique.has(key))return fail(el,what+"与已有名称重复。");
      unique.add(key);
    }
    return true;
  }
  function memberEditor(initial){
    // Existing names may contain punctuation that also separates new names.
    // Keep each original entry on its own line and show the resulting array.
    const original=initial.join("\n"),protectedNames=initial.some(name=>/[,，、;；]/u.test(name));
    const names=field("可向助手提问的群成员","textarea",original);
    names.el.required=true;
    names.el.rows=Math.min(5,Math.max(2,initial.length));
    names.el.placeholder="填写群里显示的昵称";
    const literal=field("每行一个，保留昵称中的标点","checkbox","");
    literal.el.checked=protectedNames;
    literal.box.className="line wx-literal";
    const note=hint("可用逗号、顿号、分号或换行分隔，最多 10 人。");
    const preview=node("div","wx-member-preview");
    const warning=node("p","wx-member-warning");
    note.id="wx-members-hint-"+(++serial);
    preview.id="wx-members-preview-"+serial;
    warning.id="wx-members-warning-"+serial;
    names.el.setAttribute("aria-describedby",[note.id,preview.id,warning.id].join(" "));
    preview.setAttribute("role","status");
    function values(){
      if(names.el.value===original&&literal.el.checked===protectedNames)return initial.slice();
      return names.el.value.split(literal.el.checked?/\r?\n/:/[,，、;；\r\n]/u)
        .map(name=>name.trim()).filter(Boolean);
    }
    function draw(){
      const list=values(),shown=list.slice(0,10);
      note.textContent=literal.el.checked
        ?(protectedNames?"原名单有含标点的昵称，已按行保留。取消勾选会重新拆分，请核对下方名单。":"按行区分昵称，逗号、顿号和分号会作为名字的一部分。")
        :"可用中英文逗号、顿号、分号或换行分隔，最多 10 人。";
      preview.replaceChildren(small(list.length+" / 10 人"),...shown.map(name=>node("span","",name)));
      const emoji=shown.filter(name=>/\p{Extended_Pictographic}/u.test(name));
      warning.textContent=list.length>10?"超过 10 人，请减少成员后再保存。":
        emoji.length?"「"+emoji.join("」「")+"」含表情。识别昵称时可能漏掉表情，导致消息无法转交。":"";
    }
    names.el.oninput=literal.el.onchange=()=>{draw();changed()};
    draw();
    return {box:node("div","wx-members",names.box,literal.box,note,preview,warning),el:names.el,values};
  }

  function section(group,initial){
    const rows=[],container=node("div","wx-entries");
    const title=group?"微信群":"私聊联系人";
    const count=small("");
    const add=button(group?"添加群":"添加联系人",()=>append({},true));
    const intro=group?"只添加可信成员。成员在群里点名小号后，助手会在群里回复。群内不收发附件，也不能使用管理命令。":
      "第一位是主控，负责确认群内识别结果。请填写对话标题里的备注名。";
    function order(){
      count.textContent=rows.length+" / 5";
      add.disabled=rows.length>=5;
      rows.forEach((row,i)=>{
        row.legend.textContent=title+" "+(i+1)+(!group&&!i?" · 主控":"");
        row.remove.disabled=!group&&rows.length===1;
        row.remove.setAttribute("aria-label","移除"+title+" "+(i+1));
      });
    }
    function append(item,fresh=false){
      if(fresh&&rows.length>=5)return;
      const legend=node("legend","");
      const name=field(group?"群名（不带人数）":"联系人备注名","text",item.name||"");
      const self=group&&field("小号在群里的昵称","text",item.self||"");
      name.el.required=true;
      if(group)self.el.required=true;
      const members=group&&memberEditor(item.members||[]);
      const agent=field("助手","select",item.agent||"claude",[["claude","Claude"],["codex","Codex"]]);
      const model=field("模型（可选）","text",item.model||"");
      model.el.placeholder="默认模型";
      model.el.spellcheck=false;
      const effort=field("推理强度","select","");
      function choices(value){
        effort.el.replaceChildren(new Option("默认强度",""));
        for(const level of efforts[agent.el.value])effort.el.add(new Option(level,level));
        effort.el.value=value;
      }
      choices(item.effort||"");
      const reset=small("");
      reset.setAttribute("role","status");
      let selectedAgent=agent.el.value;
      agent.el.onchange=()=>{
        if(agent.el.value===selectedAgent)return;
        selectedAgent=agent.el.value;
        model.el.value="";
        choices("");
        reset.textContent="已切换助手，本行的模型与强度已恢复默认。";
        changed();
      };
      name.el.oninput=changed;
      if(group)self.el.oninput=changed;
      effort.el.onchange=model.el.oninput=()=>{reset.textContent="";changed()};
      const remove=button("移除",()=>{
        const i=rows.indexOf(row);
        if(i<0||remove.disabled)return;
        rows.splice(i,1);
        box.remove();
        order();
        changed();
        (rows[i]?.name||rows[i-1]?.name||add).focus();
      },"danger");
      const box=node("fieldset","wx-entry",legend,
        node("div","wx-entry-head",name.box,...(group?[self.box]:[]),remove));
      if(group)box.append(members.box);
      box.append(node("div","wx-engine",agent.box,model.box,effort.box),reset);
      function read(taken){
        const prefix=legend.textContent+"的";
        const data={name:name.el.value,agent:agent.el.value};
        if(!checkName(data.name,name.el,prefix+(group?"群名":"备注名"),taken))return null;
        if(group){
          data.self=self.el.value;
          if(!checkName(data.self,self.el,prefix+"小号昵称"))return null;
          if(/^[@＠]/u.test(data.self)&&data.self!==item.self)
            return fail(self.el,prefix+"小号昵称请去掉开头的 @。");
          data.members=members.values();
          if(!data.members.length||data.members.length>10)
            return fail(members.el,prefix+"成员需要 1 至 10 人。");
          const unique=new Set();
          for(const [index,member] of data.members.entries()){
            const what=prefix+"第 "+(index+1)+" 位成员";
            // Historical control files can contain a leading mention sign.
            // Keep its spelling, but don't add another copy of that identity.
            if(/^[@＠]/u.test(member)&&!item.members?.includes(member))
              return fail(members.el,what+"请去掉开头的 @。");
            const nickname=member.replace(/^[@＠]+/u,"").trim();
            if(!checkName(nickname,members.el,what,unique))return null;
          }
        }
        const value=model.el.value;
        if(value&&!/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/u.test(value))
          return fail(model.el,prefix+"模型名需以字母或数字开头，最多 64 位，只能使用字母、数字、点、下划线和短横线。");
        if(value)data.model=value===item.model&&data.agent===(item.agent||"claude")?value:value.toLowerCase();
        if(effort.el.value)data.effort=effort.el.value;
        return data;
      }
      const row={legend,remove,name:name.el,read};
      rows.push(row);
      container.append(box);
      order();
      if(fresh){changed();name.el.focus()}
    }
    for(const item of initial)append(item);
    return {
      box:node("section","wx-section",line(node("h3","",title),count,spacer(),add),hint(intro),container),
      read(taken){
        if(rows.length>5)return fail(rows[5].name,title+"最多 5 个。");
        const list=[];
        for(const row of rows){
          const item=row.read(taken);
          if(!item)return null;
          list.push(item);
        }
        return list;
      }
    };
  }

  const people=direct?section(false,rec.contacts?.length?rec.contacts:[{name:rec.contact||""}]):null;
  const groups=roomsEnabled?section(true,rec.groups||[]):null;
  const submit=node("button","primary","保存名单");
  submit.type="submit";
  const bar=node("div","wx-save",error,state,line(spacer(),button("取消",()=>dialog.close()),submit));
  editor.append(hint("模型和推理强度留空时使用默认设置。切换助手会清空同一行的模型和强度。"),
    people?.box||hint("本机未启用私聊，原联系人名单将保留。"),
    groups?.box||hint("本机未启用群聊，原群名单将保留。"),bar);
  editor.onsubmit=async event=>{
    event.preventDefault();
    if(busy||submit.disabled)return;
    clearError();
    if((!people&&!rec.savedContacts?.length)||(!groups&&!Array.isArray(rec.savedGroups))){
      error.textContent="无法核对原名单，请刷新后重试。";
      return;
    }
    const kept=rec.savedContacts||rec.savedGroups||[];
    const taken=new Set(kept.map(entry=>entry.name.toLowerCase()));
    const contacts=people?people.read(taken):rec.savedContacts;
    if(!contacts)return;
    const rooms=groups?groups.read(taken):rec.savedGroups;
    if(!rooms)return;
    const payload={contacts,groups:rooms};
    if(new TextEncoder().encode(JSON.stringify(payload)).length>4096){
      error.textContent="名单超过 4096 字节，请缩短名称或减少条目。";
      return;
    }
    await run(async()=>{
      submit.disabled=editor.inert=true;
      editor.setAttribute("aria-busy","true");
      try{
        await change(rec,"contacts",payload);
      }catch(err){
        error.textContent=(err instanceof TypeError?"连接中断，请检查本机程序。":err.message)+" 草稿已保留，请核对后重新保存。";
        return;
      }finally{
        submit.disabled=editor.inert=false;
        editor.removeAttribute("aria-busy");
        if(error.textContent)submit.focus();
      }
      if(editor.isConnected)dialog.close();
      await refresh();
      notify("已保存微信名单");
    });
  };
  show(direct&&roomsEnabled?"微信号与群":direct?"私聊联系人":"微信群",editor);
}
function resources(rec){
  const r=resourceFields(rec);
  show("调整资源",form("保存",()=>{
    const next=r.read();
    if(rec.state==="stopped"&&next.cpus===rec.cpus&&next.memoryMB===rec.memoryMB)
      throw Error("请先修改核数或内存。");
    return change(rec,"resources",next);
  },r.box));
}
function stationAge(seconds,compact=false){
  const mins=Math.floor(seconds/60),hours=Math.floor(mins/60);
  if(mins<1)return "不到 1 分钟";
  if(mins<60)return mins+" 分钟";
  if(hours<24)return hours+" 小时"+(!compact&&mins%60?" "+mins%60+" 分钟":"");
  return Math.floor(hours/24)+" 天"+(!compact&&hours%24?" "+hours%24+" 小时":"");
}
function stationElapsed(stamp,now){
  const time=typeof stamp==="string"?Date.parse(stamp):NaN;
  return Number.isFinite(time)?Math.max(0,(now-time)/1000):null;
}
function stationBytes(bytes){
  if(bytes<1024)return bytes+" B";
  for(const unit of ["KB","MB","GB","TB"]){
    bytes/=1024;
    if(bytes<1024||unit==="TB")return bytes.toFixed(1)+" "+unit;
  }
}
function stationBadge(rec,now=Date.now()){
  const c=rec.compute;
  if(rec.role==="comm"||rec.computeDisabled||!c?.paired)return null;
  const badge=(text,bad)=>node("span","pill "+(bad?"failed":"running"),"算力站 "+text);
  if(c.pairedCount>1&&Number.isInteger(c.onlineCount)){
    return badge("在线 "+c.onlineCount+"/"+c.pairedCount,c.onlineCount===0);
  }
  if(!c.online){
    const age=stationElapsed(c.lastOnline,now);
    return badge(age===null?"离线":"离线 "+stationAge(age,true),true);
  }
  return badge(c.paused?"暂停":"在线",c.paused);
}
// Inventory controls are never derived from a cached badge. The fallback
// also accepts the combined record used by the stdin demonstration.
const inventory=rec=>rec?.stationInventory??(Array.isArray(rec?.compute?.stations)?rec.compute:null);
let stationDetails=null;
async function stationReport(rec){
  const view=await request("/api/workspaces/"+rec.id+"/compute");
  const box=node("div","stack station-report");
  stationDetails={rec,box};
  renderStationReport(box,view);
  show("站点状态 · "+rec.id,hint("此页每 5 秒读取站点状态。派发目标与一号站的观测分开显示。"),
    box,line(spacer(),button("返回站点",()=>stations(rec))));
}
const reportTiers=[["task","①","固定任务"],["script","②","受控程序"],["native","③","原生运行"]];
function stationSlotBadge(s){
  if(s.paired&&s.expired)return node("span","pill failed","已到期");
  if(!s.online){
    if(s.paired)return node("span","pill failed","离线");
    return node("span","pill",s.waiting?"待确认":"空位");
  }
  if(s.paused)return node("span","pill failed","暂停");
  if(!Array.isArray(s.effective))return node("span","pill running","在线");
  const tiers=reportTiers.filter(([key])=>s.effective.includes(key)).map(([,number])=>number).join("");
  return node("span",tiers?"pill running":"pill failed","在线，生效 "+(tiers||"无"));
}
function stationTierTable(view,first){
  if(!Array.isArray(view.server)||!Array.isArray(view.set))return null;
  const fields=["服务器上限","这一套","电脑主人","生效"];
  const present=view.online===true;
  const head=node("tr","",...["档",...fields].map(label=>node("th","",label)));
  const body=reportTiers.map(([key,number,name])=>{
    const enabled=view.server.includes(key);
    const owner=present&&Array.isArray(view.station)?(view.station.includes(key)?"同意":"没同意"):"—";
    const effective=present&&!first?.expired&&!view.paused&&Array.isArray(view.effective)&&view.effective.includes(key);
    const values=[enabled?"允许":"没开",enabled?(view.set.includes(key)?"开":"关"):"—",owner,effective?"✓":"—"];
    const cells=values.map((value,i)=>{
      const cell=node("td",value==="✓"?"tier-active":"",value);
      cell.dataset.label=fields[i];
      if(i===1&&!enabled)cell.title="这台服务器安装时没开";
      return cell;
    });
    return node("tr","",node("th","",number+" "+name),...cells);
  });
  return node("table","station-tiers",node("caption","","一号站档位"),node("thead","",head),node("tbody","",...body));
}
function stationWorkload(w){
  const within=(n,lo,hi)=>Number.isSafeInteger(n)&&n>=lo&&n<=hi;
  if(!w||!within(w.maxJobs,1,16)||!within(w.cpuPercent,10,100)||!within(w.memoryMB,512,1048576)||
    !Array.isArray(w.running)||w.running.length>24)return null;
  const jobs=[];
  for(const job of w.running){
    if(typeof job?.id!=="string"||!/^[a-z2-7]{26}$/.test(job.id)||
      typeof job.task!=="string"||!/^[A-Za-z\u4e00-\u9fff]{1,24}$/u.test(job.task)||
      !["running","cancelling"].includes(job.state))continue;
    const cancelling=job.state==="cancelling";
    jobs.push(node("li","",node("strong","",job.task),
      node("span",cancelling?"pill failed":"pill running",cancelling?"正在取消":"运行中"),node("code","",job.id)));
  }
  return node("section","station-workload",node("strong","","运行中任务（"+jobs.length+"）"),
    hint("资源上限：同时 "+w.maxJobs+" 个任务，CPU "+w.cpuPercent+"%，内存 "+w.memoryMB+" MiB"),
    jobs.length?node("ul","",...jobs):hint("当前没有运行中的任务。"));
}
function renderStationReport(box,view){
  const stamp=value=>value?value.replace("T"," ").replace("Z"," UTC"):"暂无记录";
  const now=Date.now();
  const lines=[];
  const stations=Array.isArray(view.stations)?view.stations.slice(0,3).filter(s=>[1,2,3].includes(s?.slot)):[];
  if([1,2,3].includes(view.maxStations))lines.push(line(node("h3","","算力站"),spacer(),small("最多 "+view.maxStations+" 台")));
  for(const s of stations){
    const detail=node("div","item",node("strong","",s.slot+" 号站 · "+(s.label||"未命名")),
      small(s.version||"未报告版本"),stationSlotBadge(s));
    lines.push(detail);
    if(s.lastOnline){
      const age=stationElapsed(s.lastOnline,now);
      const offline=!s.online&&age!==null?"离线 "+stationAge(age)+" · ":"";
      lines.push(small(offline+"上次在线 "+stamp(s.lastOnline)));
    }
    if(s.pendingExpires)lines.push(small(s.pendingExpires==="9999-12-31T23:59:59Z"?"等待安装 · 长期有效":"等待截止 "+stamp(s.pendingExpires)));
    if(s.expires)lines.push(small("到期 "+stamp(s.expires)));
  }
  const summary=[node("h3","","一号站观测")];
  const first=stations.find(s=>s.slot===1);
  if(view.online===true){
    if(!first?.expired&&!view.paused&&Array.isArray(view.set)&&!view.set.length)summary.push(hint("在线，但这一套一档都没开"));
    if(view.updateVersion)summary.push(line(small("有新版本"),node("strong","",view.updateVersion)));
    const age=stationElapsed(view.since,now);
    if(age!==null)summary.push(line(small("本次连接"),age<60?"刚连上":stationAge(age),small(stamp(view.since))));
    if(view.rttMs)summary.push(line(small("往返延迟"),view.rttMs+" ms"));
    const workload=stationWorkload(view.workload);
    if(workload)summary.push(workload);
    if(typeof view.vmDesktopConnected==="boolean")summary.push(line(small("虚拟机桌面"),view.vmDesktopConnected?"已连接桌面":"无桌面连接"));
    if(typeof view.vmWebSharing==="boolean")summary.push(line(small("经 VPS 访问虚拟机网页服务"),view.vmWebSharing?"电脑主人已允许":"电脑主人已关闭"));
  }
  const x=view.lastXfer;
  const age=stationElapsed(x?.at,now);
  if(age!==null&&["get","put"].includes(x.kind)&&Number.isSafeInteger(x.bytes)&&x.bytes>0&&Number.isSafeInteger(x.ms)&&x.ms>0){
    const rate=stationBytes(Math.floor(x.bytes*1000/x.ms))+"/秒";
    const when=age<60?"刚才":stationAge(age)+"前";
    summary.push(node("div","stack",
      line(small(x.kind==="get"?"最近取回":"最近上传"),node("strong","",stationBytes(x.bytes)),rate),
      line(small(x.bytes+" 字节"),small(x.ms+" ms"),small(when),small(stamp(x.at)))));
  }
  if(summary.length===1)summary.push(hint("暂无一号站的运行数据。"));
  const tiers=stationTierTable(view,first);
  if(tiers)summary.push(tiers,hint("三层都允许的档位才能生效。文件收发至少需要一档生效。"));
  box.replaceChildren(...lines,...summary);
}

async function desktopPreferences(rec,slot){
  const base="/api/workspaces/"+rec.id+"/stations/"+slot+"/";
  const previous=content.firstElementChild;
  const d=await request(base+"state");
  if(!dialog.open||content.firstElementChild!==previous)return;
  const cfg=d.settings, status=d.status;
  const ready=status.effective.includes("task");
  const state=d.expired?"授权到期":cfg.disconnected?"连接已关闭":!status.online?"等待电脑上线":
    cfg.paused?"已暂停":!status.allowed.includes("task")?"工作区未授权":!ready?"电脑未允许":"可接收任务";
  const limits=[
    ["max_jobs","并发任务数",1,d.jobs_max],
    ["cpu_percent","CPU 上限 (%)",10,100],
    ["memory_mb","内存上限 (MiB)",512,d.memory_max_mb],
    ["folder_gb","共享目录上限 (GiB)",1,100000]
  ].map(([key,label,min,max])=>{
    const c=field(label,"number",cfg[key]);
    Object.assign(c.el,{name:key,min,max,step:1,required:true});
    return {key,...c};
  });
  const toggle=(label,checked)=>{
    const c=field(label,"checkbox","");
    c.el.checked=checked;
    c.box.className="line";
    return c;
  };
  const auto=toggle("关闭自动更新",!!cfg.update_disabled);
  const names={task:"固定任务",script:"脚本验证",native:"客机操作"};
  const tiers=d.supported.map(k=>({key:k,...toggle(names[k]||k,cfg.tiers.includes(k))}));
  const work=d.activity==="unknown"?null:d.activity.split(",").map(Number);
  const summary=work?"运行中 "+work[0]+" · 排队 "+work[1]+" · 取消中 "+work[2]:
    "暂时没有这台电脑的任务数据。";
  const current={tiers:cfg.tiers.filter(k=>d.supported.includes(k)),paused:!!cfg.paused,
    update_disabled:!!cfg.update_disabled};
  for(const f of limits)current[f.key]=cfg[f.key];
  const dirty=()=>auto.el.checked!==current.update_disabled||
    tiers.some(t=>t.el.checked!==current.tiers.includes(t.key))||
    limits.some(f=>f.el.valueAsNumber!==current[f.key]);
  const title=line(node("strong","",d.label||("电脑 "+slot)),small(rec.id),
    spacer(),node("span","pill "+(ready?"running":""),state));
  const controls=node("section","station-choices");
  const action=line(), note=hint(""), name=slot+" 号站 · 电脑设置";
  const reload=button("重新读取",()=>run(()=>desktopPreferences(rec,slot)));
  let stale=false;
  const present=()=>dialog.open&&title.isConnected;
  const post=(path,body,done)=>run(async()=>{
    if(stale||!present())return;
    const page=content.lastElementChild;
    const visible=()=>present()&&page===content.lastElementChild;
    const data=path==="online"?{op:"stations",id:rec.id,slot}:body;
    const dest=path==="online"?"/lab/event":base+path;
    try{
      await request(dest,data,undefined,undefined,undefined,d);
    }catch(e){
      if(!visible())return;
      if(["STALE_STATION","STALE_ACTIVITY","NOT_FOUND"].includes(e.code)){
        stale=true;
        render();
      }
      throw e;
    }
    if(visible())dialog.close();
    await refresh();
    if(!dialog.open)notify(done);
  });
  // The confirmation is a different page of this dialog. Keep the exact
  // draft nodes alive so backing out cannot write or erase an edit.
  const ask=(caption,description,proceed)=>{
    if(busy||!present()||stale)return;
    show(caption+"？",title,hint(description),hint("上次读取 · "+summary),
      line(spacer(),button("返回设置",render),button("确认"+caption,proceed,"danger")));
  };
  const pause=button(current.paused?"恢复接单":"暂停接单",()=>{
    if(dirty())return;
    const save=()=>post("settings",{...current,paused:!current.paused},
      current.paused?"已解除暂停，请核对在线状态和授权":"已暂停接单");
    if(!current.paused&&(!work||work.some(Boolean)))
      ask("暂停接单","暂停会停止这台电脑上排队和运行中的任务。恢复后需要重新提交。",save);
    else return save();
  });
  const connection=button(cfg.disconnected?"请求重连":"暂时离线",()=>{
    if(dirty())return;
    const save=()=>post("connection",{disconnected:!cfg.disconnected},
      cfg.disconnected?"已请求重连，等待电脑上线":"已离线，配对和设置已保留");
    if(!cfg.disconnected)ask("暂时离线","隔离区将无法使用这台电脑，排队和运行中的任务将停止。保留配对，可随时请求重连。",save);
    else return save();
  });
  const online=!cfg.disconnected&&!status.online&&!d.expired?
    button("模拟电脑上线",()=>!dirty()&&post("online",null,"已模拟电脑上线")):null;
  const actions=[pause,connection,...(online?[online]:[])];
  action.append(...actions,spacer(),reload);
  controls.append(line(node("strong","","固定任务"),small("上次读取")),node("p","",summary),action,note);
  const tierNote=hint("工作区授权和本机选择都允许的档位才能使用。取消档位会停止该档位下的任务，恢复后需重新提交。");
  const resources=node("div","pair",...limits.map(c=>c.box));
  const info=hint("模拟电脑有 "+d.host.cpu_count+" 核、"+d.host.memory_mb+" MiB 内存。资源和更新选项不会修改宿主机。");
  const save=node("button","primary","保存电脑设置");
  save.type="submit";
  const formBox=node("form","",line(...tiers.map(t=>t.box)),tierNote,resources,auto.box,info,
    line(button("返回站点",()=>{if(!busy)stations(get(rec.id)||rec)}),spacer(),save));
  function sync(){
    const changed=dirty();
    save.disabled=stale;
    for(const b of actions)b.disabled=stale||changed;
    note.hidden=!changed&&!stale;
    note.textContent=stale?"当前内容已过期。重新读取会丢弃未保存的修改。":
      "请先保存修改，或重新读取以放弃修改，再切换接单与连接状态。";
    reload.textContent=changed?"放弃修改并重新读取":"重新读取";
  }
  function render(){
    sync();
    show(name,title,controls,formBox);
  }
  formBox.oninput=sync;
  formBox.onchange=sync;
  formBox.onsubmit=e=>{
    e.preventDefault();
    if(stale||busy||!present())return;
    const body={tiers:tiers.filter(t=>t.el.checked).map(t=>t.key),
      paused:current.paused,update_disabled:auto.el.checked};
    for(const f of limits)body[f.key]=f.el.valueAsNumber;
    const send=()=>post("settings",body,"已保存电脑设置");
    const removed=current.tiers.filter(k=>!body.tiers.includes(k));
    if(removed.length&&(!work||work.some(Boolean)||removed.some(k=>k!=="task")))
      ask("关闭档位","将停止这些档位的任务 · "+removed.map(k=>names[k]||k).join("、"),send);
    else return send();
  };
  render();
}

function stations(rec){
  if(rec.computeDisabled){
    show("本地算力站 · "+rec.id,hint("导入的主机配置未启用算力站。当前分区无法登记站点或运行固定任务。"));
    return;
  }
  if(!inventory(rec)&&rec.state!=="failed"){
    show("本地算力站 · "+rec.id,hint("尚未取得站点清单，请稍后重新加载。"));
    return;
  }
  const list=inventory(rec)?.stations||[];
  const mode=field("选择策略","select",inventory(rec)?.mode||rec.stationMode||"single",[["single","单算力站"],["multi","多算力站"]]);
  const checks=[1,2,3].filter(slot=>slot<=(rec.stationLimit??3)||list.some(v=>v.slot===slot)).map(slot=>{
    const prior=list.find(v=>v.slot===slot);
    const el=field(prior?.label||("本机 "+slot+" 号"),"checkbox","");
    el.el.checked=!!prior;
    el.box.className="line";
    return {slot,prior,el};
  });
  const f=form("保存站点",()=>eventCall("stations",{id:rec.id,mode:mode.el.value,
    stations:checks.filter(c=>c.el.el.checked).map(c=>c.prior||{slot:c.slot,label:"本机 "+c.slot+" 号",online:true})}),
    mode.box,hint("勾选模拟已配对的站点，每台使用独立的临时目录。取消勾选将清空对应的测试目录。"),...checks.map(c=>c.el.box));
  const nodes=[f,line(spacer(),button("查看站点状态",()=>run(()=>stationReport(rec))))];
  if(list.length){
    const on=inventory(rec).taskEnabled;
    nodes.push(line(node("strong","","固定任务"),small(on?"允许":"已停用"),spacer(),
      button(on?"暂停任务授权":"恢复任务授权",()=>update(()=>change(rec,"compute/tiers",{tiers:on?[]:["task"]})))));
    nodes.push(hint("取消授权会阻止新的固定任务，站点和待处理消息保留。"));
    for(const s of list){
      const disconnect=()=>show("断开算力站",hint("将清空「"+s.label+"」的临时目录，保留槽位备注。"),
        line(spacer(),button("取消",()=>stations(rec)),button("确认断开",()=>update(()=>change(rec,"compute/disconnect",{slot:s.slot})),"danger")));
      nodes.push(line(s.label||("站点 "+s.slot),spacer(),button(s.slot+" 号电脑设置",()=>run(()=>desktopPreferences(rec,s.slot))),button("断开 "+s.slot+" 号站",disconnect)));
    }
  }
  if(selected.work===rec.id&&list.length){
    nodes.push(hint("当前选择"),line(...list.map(s=>{
      const b=button((s.slot===selected.slot?"✓ ":"")+s.label,()=>update(()=>eventCall("select",{slot:s.slot})));
      b.disabled=s.slot===selected.slot||!s.online;
      return b;
    })));
  }
  show("本地算力站",...nodes);
}

const defaultRegion={timezone:"America/Los_Angeles",locale:"C.UTF-8",screen:"1600x900"};
// This inventory is the offline LocaleObservation fixture, plus a saved selection.
const panelZones=[
  ["America/Los_Angeles","洛杉矶","美国 美洲 西海岸 太平洋"],
  ["America/New_York","纽约","美国 美洲 东海岸"],
  ["Asia/Shanghai","上海","中国 北京 亚洲"],
  ["Asia/Tokyo","东京","日本 亚洲"],
  ["Europe/London","伦敦","英国 欧洲"],
  ["UTC","协调世界时","标准时间"],
  ["Etc/UTC","协调世界时","标准时间"]
];
const panelLocales=[
  ["C.UTF-8","C.UTF-8（默认）"],["en_US.UTF-8","英语 · en_US.UTF-8"],
  ["zh_CN.UTF-8","中文 · zh_CN.UTF-8"],["en_GB.UTF-8","英语 · en_GB.UTF-8"],
  ["ja_JP.UTF-8","日语 · ja_JP.UTF-8"]
];
const panelSizes=["1280x720","1366x768","1600x900","1920x1080","2560x1440"];
function panelZoneTitle(id,name,now){
  let offset="";
  try{
    const parts=new Intl.DateTimeFormat("en",{timeZone:id,timeZoneName:"shortOffset"}).formatToParts(now);
    const gmt=parts.find(p=>p.type==="timeZoneName")?.value||"";
    if(/^GMT([+-]\d{1,2}(:\d{2})?)?$/.test(gmt))offset=" UTC"+(gmt.slice(3)||"+0");
  }catch{} // Keep the saved zone even when this browser has no offset for it.
  return name+offset+" · "+id;
}
function regionControls(saved){
  const region=saved||defaultRegion;
  const zones=panelZones.slice(),languages=panelLocales.slice();
  const knownZone=zones.some(([id])=>id===region.timezone);
  const knownLocale=languages.some(([id])=>id===region.locale);
  if(!knownZone)zones.push([region.timezone,"已保存",""]);
  if(!knownLocale)languages.push([region.locale,region.locale+"（已保存）"]);
  const search=field("搜时区","search","");
  search.el.placeholder="城市、地区或时区名";
  const tz=field("时区","select",region.timezone,[]);
  const feedback=small("");
  feedback.setAttribute("role","status");
  const now=new Date();
  const choices=zones.map(([id,name,keywords])=>({
    id,title:panelZoneTitle(id,name,now),
    words:(id+" "+id.replaceAll("/"," ").replaceAll("_"," ")+" "+name+" "+keywords).toLowerCase()
  }));
  const filter=()=>{
    const query=search.el.value.trim().toLowerCase().split(/\s+/).filter(Boolean);
    const selected=tz.el.value||region.timezone;
    const matches=choices.filter(z=>query.every(q=>z.words.includes(q)));
    const fallback=choices.find(z=>z.id===selected&&!matches.includes(z));
    if(fallback)matches.push(fallback);
    tz.el.replaceChildren(...matches.map(z=>new Option(z.title,z.id)));
    tz.el.value=selected;
    const n=matches.length-(fallback?1:0);
    feedback.textContent=query.length?(n?"匹配 "+n+" 项。":"没有匹配的时区。")+
      (fallback?"保留已选时区，清空搜索可查看全部。":""):"";
    feedback.hidden=!query.length;
  };
  search.el.oninput=filter;
  tz.el.onchange=filter;
  filter();
  const lang=field("语言环境","select",region.locale,languages);
  const sizes=panelSizes.map(v=>[v,v.replace("x"," × ")+(v===defaultRegion.screen?"（默认）":"")]);
  const size=field("桌面分辨率","select",panelSizes.includes(region.screen)?region.screen:"other",
    [...sizes,["other","自定义"]]);
  const custom=field("自定义分辨率","text",region.screen);
  custom.el.placeholder="例如 1440x900";
  custom.el.maxLength=16;
  const problem=node("p","region-problem");
  problem.id="region-screen-error";
  problem.setAttribute("role","alert");
  custom.el.setAttribute("aria-errormessage",problem.id);
  custom.el.oninput=()=>{
    custom.el.removeAttribute("aria-invalid");
    problem.textContent="";
  };
  size.el.onchange=()=>{
    custom.el.oninput();
    custom.box.hidden=custom.el.disabled=size.el.value!=="other";
  };
  size.el.onchange();
  const box=node("div","stack region-fields",search.box,tz.box,feedback,lang.box,size.box,custom.box,problem,
    hint("本机模拟清单有 7 个时区和 5 种语言环境。桌面宽 800 至 3840，高 600 至 2160。"));
  if(!knownZone||!knownLocale)box.append(hint("当前设置有清单外的值。保留原选项时，只提交其他更改。"));
  const read=(creating=false)=>{
    const screen=size.el.value==="other"?custom.el.value.trim():size.el.value;
    const dims=/^([1-9]\d{2,3})x([1-9]\d{2,3})$/.exec(screen);
    if(!dims||+dims[1]<800||+dims[1]>3840||+dims[2]<600||+dims[2]>2160){
      const group=box.closest("details");
      if(group)group.open=true;
      problem.textContent="分辨率应写成宽x高，例如 1440x900。宽 800 至 3840，高 600 至 2160。";
      custom.el.setAttribute("aria-invalid","true");
      custom.el.focus();
      throw Object.assign(Error(problem.textContent),{feedback:problem});
    }
    const values={timezone:tz.el.value,locale:lang.el.value,screen};
    if(!values.timezone||!values.locale)throw Error("请选择时区和语言环境。");
    // An unchanged imported value is kept on the server without re-probing
    // it against the smaller local inventory. New records omit defaults.
    if(creating){
      for(const k of Object.keys(values))if(values[k]===defaultRegion[k])delete values[k];
    }else{
      if(!knownZone&&values.timezone===region.timezone)delete values.timezone;
      if(!knownLocale&&values.locale===region.locale)delete values.locale;
    }
    return values;
  };
  return {box,read};
}
function regionSummary(identity){
  const v=identity||defaultRegion;
  const status=v.configured?"已配置":"默认";
  const own=typeof v.machineIdSet==="boolean"?" · 机器标识"+(v.machineIdSet?"已单独设置":"未单独设置"):"";
  return status+" · "+v.timezone+" · "+v.locale+" · "+v.screen+own;
}
function language(rec){
  const region=regionControls(rec.identity);
  show("区域与桌面",hint(regionSummary(rec.identity)),form("保存设置",()=>change(rec,"identity",region.read()),
    region.box,hint(rec.role==="work"?"下次执行任务时，网关会把此时区和语言发送给算力站。":"此处设置仅用于通讯区。")),
    button("恢复默认设置",()=>update(()=>change(rec,"identity/clear"))));
}
function workspacePort(rec){
  const title=roles[rec.role]+"端口";
  const first=Math.floor(rec.port/1000)*1000+768;
  const mode=field("更换方式","select","auto",[["auto","自动选择"],["manual","手动指定"]]);
  const port=field("新端口（四位数字）","text","");
  Object.assign(port.el,{inputMode:"numeric",required:true,autocomplete:"off"});
  const options=node("div","stack");
  const submit=node("button","primary");
  const impact=rec.state==="running"?"本次操作会模拟重启服务，完成后仍为运行中。":
    rec.state==="failed"?"可手动指定当前端口重试。成功后分区转为已停止。":"更换后分区保持停止。";
  const f=node("form","",
    line(node("strong","",rec.name||rec.id),spacer(),"当前端口 "+rec.port),
    mode.box,options,hint(impact),
    ...(rec.linkedFrom?.length?[hint("更换成功后，请在通讯区 "+rec.linkedFrom.join("、")+" 的详情中重新配对会话通道。")]:[]),
    hint("只更新本地模拟记录。开放端口清单保持不变，本机不会监听新端口。"),
    line(spacer(),button("取消",()=>details(rec)),submit));
  mode.el.onchange=()=>{
    content.querySelector(".warning")?.remove();
    const manual=mode.el.value==="manual";
    submit.textContent=manual?"确认指定端口":"确认自动更换";
    if(manual)options.replaceChildren(port.box,hint("当前端口所在范围为 "+first+" 至 "+(first+7)+"。请指定主机端口组内的空闲端口。"));
    else options.replaceChildren(hint("跳过当前端口，在主机端口组内选择编号最小的空闲端口。"));
  };
  f.onsubmit=e=>{
    e.preventDefault();
    update(()=>{
      const body={};
      if(mode.el.value==="manual"){
        if(!/^[6-9]7(?:6[89]|7[0-5])$/.test(port.el.value))throw Error("请输入端口组内的四位端口号。");
        body.port=Number(port.el.value);
        if(body.port===rec.port&&rec.state!=="failed")throw Error("请选择与当前端口不同的端口。");
      }
      return change(rec,"port",body);
    },()=>{
      const current=get(rec.id);
      if(current)notify(rec.id+" 的"+title+"已更新为 "+current.port+"。");
    });
  };
  mode.el.onchange();
  show("更换"+title+" · "+rec.id,f);
}

function ports(rec){
  const state={listening:"模拟监听",conflict:"冲突",stopped:"已停止",failed:"失败"};
  const entries=[0,1,2,3].map(i=>{
    const row=rec.openPorts[i];
    const port=field("端口 "+(i+1),"number",row?.port||"");
    Object.assign(port.el,{min:1024,max:65535});
    const name=field("别名","text",rec.openPortNames[row?.port]||"");
    name.el.maxLength=16;
    const line=node("div","stack",node("div","pair",port.box,name.box));
    if(row)line.append(small(state[row.state]||row.state));
    return {port:port.el,name:name.el,line};
  });
  show("端口清单",form("保存清单",()=>{
    const names={},ports=[];
    for(const {port,name} of entries){
      if(!port.value&&!name.value)continue;
      if(!port.value||ports.includes(+port.value))throw Error("请检查空端口或重复编号。");
      ports.push(+port.value);
      if(name.value.trim())names[port.valueAsNumber]=name.value.trim();
    }
    ports.sort((a,b)=>a-b);
    return change(rec,"open-ports",{ports,names});
  },hint("每个分区最多 4 项。留空可移除。只检查模拟资源冲突，不会在本机监听或转发。"),
    ...entries.map(e=>e.line),hint("别名最多 16 字，首尾限汉字、字母或数字。")));
}

async function access(rec,fresh){
  const view=fresh?await change(rec,"pairing"):await request("/api/workspaces/"+rec.id+"/link");
  const children=[hint("只校验本地测试数据。不会生成可登录的链接或绑定真实设备。"),
    line(node("strong","",rec.name),"端口 "+view.port),
    line("配对信息",small(view.pairing?"本工作区校验通过":"不可用"))];
  if(!fresh)children.push(line("浏览器入口",small(view.browser?"有启动记录":"未找到")));
  children.push(line(spacer(),button(fresh?"查看启动记录":"检查新配对码",()=>run(()=>access(rec,!fresh)),"primary")));
  show(fresh?"Orca 新配对检查":"Orca 启动检查",...children);
}
function storageView(scan,result){
  const rows=[];
  const mib=n=>n==null?"未知":n.toLocaleString("zh-CN",{maximumFractionDigits:1})+" MiB";
  const bytes=n=>mib(n/1048576);
  if(result){
    for(const r of result.results)rows.push(line(node("strong","",r.id),
      small((r.ok?"模拟释放 ":"未完成 ")+bytes(r.bytes)),small(r.reason||"")));
  }
  const size=scan.disk;
  if(size?.freeMB!=null){
    const summary=node("section","storage-root",
      line(node("h3","","根分区"),spacer(),node("strong","","剩余 "+mib(size.freeMB))));
    if(size.totalMB>0&&size.totalMB>=size.freeMB){
      const meter=node("meter","");
      meter.max=size.totalMB;
      meter.value=size.totalMB-size.freeMB;
      meter.setAttribute("aria-label","根分区已用空间（MiB）");
      summary.append(meter,small("已用 "+mib(meter.value)+"，共 "+mib(size.totalMB)));
    }
    rows.push(summary);
  }else rows.push(hint("当前清单没有根分区容量记录。"));
  if(scan.partial)rows.push(hint("部分清单仍不完整。尚未扫描完的分区不列出总用量。"));
  const usage=(title,values,label,amount)=>{
    if(!values?.length)return;
    const list=node("dl","storage-list");
    for(const v of values){
      list.append(node("div","",node("dt","",label(v)),node("dd","",amount(v))));
    }
    rows.push(node("section","storage-group",node("h3","",title),list));
  };
  usage("各分区家目录占用",scan.homes,v=>v.ws,v=>bytes(v.bytes));
  usage("大目录与文件",scan.big,
    v=>node("span","storage-path",node("small","",v.ws),node("bdi","",v.path)),v=>bytes(v.bytes));
  usage("未使用的数据盘",scan.dataDisks,v=>v.name,v=>mib(v.sizeMB));
  if(!scan.items.length)rows.push(hint("当前没有可清理的模拟文件。"));
  else{
    rows.push(node("h3","storage-heading","可清理项"));
    const checks=scan.items.map(i=>{
      const entry=field((i.ws?i.ws+" · ":"")+i.label+" · "+bytes(i.bytes),"checkbox","");
      entry.box.className="line storage-choice";
      entry.el.checked=i.checked;
      entry.el.disabled=!!i.skipped;
      if(i.skipped)entry.box.append(small(i.skipped));
      return {entry,id:i.id};
    });
    const action=button("模拟清理所选项",()=>run(async()=>{
      const items=checks.filter(c=>c.entry.el.checked&&!c.entry.el.disabled).map(c=>c.id);
      if(!items.length)throw Error("请先选择清理项。");
      const out=await request("/api/host/clean",{items});
      storageView(await request("/api/host/clean"),out);
    }),"primary");
    rows.push(...checks.map(c=>c.entry.box),line(spacer(),action));
  }
  show("主机空间",hint("仅处理内存中的合成清单，不读取或删除本机文件。"),...rows);
}

async function runtime(){
  const r=await request("/api/orca-runtime");
  const children=[
    hint("这里使用示例版本和更新记录，所有操作仅作用于当前进程。"),
    line("当前版本",node("strong","",r.installed||"未知"),spacer(),"可用版本",node("strong","",r.latest||"无样本")),
    line("运行中",small(r.running.join("、")||"无")),
    line("待重启",small(r.stale.join("、")||"无"))
  ];
  if(r.job){
    children.push(line("最近任务",node("strong","",({running:"更新中",done:"更新完成",failed:"未完成"})[r.job.state])),
      node("div","log",...r.job.lines.map(s=>node("p","",s))));
  }
  if(r.ready&&r.newer&&r.job?.state!=="running"){
    children.push(hint("模拟更新会依次暂停和恢复双方的 Orca 服务。"),
      line(spacer(),button("模拟更新",()=>run(async()=>{
        await request("/api/orca-runtime/update",{});
        await refresh();
        await runtime();
      }),"primary")));
  }
  if(!r.latest)children.push(hint("使用 demo 启动面板可加载示例版本。"));
  show("Orca 运行时",...children);
}

async function clientPreview(rec,kind="ps1"){
  const path="/api/workspaces/"+rec.id+"/";
  const [entry,client,server]=await Promise.all([
    request(path+"tunnel"),request("/api/client-script?kind="+kind),request("/api/server-address")
  ]);
  const fields=[line(small("工作区端口"),node("strong","",String(entry.port)))];
  if(rec.setupVersion>=1){
    const [rdp,vnc,desktop]=await Promise.all([
      request(path+"rdp-tunnel"),request(path+"novnc-tunnel"),change(rec,"rdp-password")
    ]);
    fields.push(line(small("RDP"),String(rdp.port),small("noVNC"),String(vnc.port)),
      hint(desktop.available?"根据已安装的环境推断桌面已准备，未读取口令。":"暂无可用的桌面观察。"));
  }else fields.push(hint("环境准备完成后才有桌面端口。"));
  const target=field("客户端类型","select",kind,[
    ["ps1","Windows · PowerShell"],["cmd","Windows · CMD"],["command","macOS"],["pl","Perl"]
  ]);
  target.el.onchange=()=>run(()=>clientPreview(rec,target.el.value));
  show("访问预览 · "+rec.id,...fields,target.box,line(small("文件名"),client.name,small("端口组 "+client.group)),
    hint(server.redacted?"仅显示模拟记录。服务器地址已隐去，不生成连接命令或下载文件。":""),
    line(spacer(),button("返回详情",()=>details(rec))));
}
const modeName={follow:"跟随默认",pinned:"固定选择",blocked:"已停用"};
async function chooseExit(rec,note=""){
  const cat=await request("/api/mihomo"), current=cat.workspaces.find(r=>r.id===rec.id);
  const editable=["stopped","failed"].includes(rec.state);
  const list=node("div","");
  const back=()=>run(()=>chooseExit(rec));
  const action=(label,fn)=>button(label,()=>run(fn));
  async function reload(msg){
    await refresh();
    await chooseExit(get(rec.id),msg);
  }
  const preview=async(op,q,title)=>{
    const url="/api/mihomo/"+op;
    const view=await request(url,{...q,dryRun:true});
    const affects=view.affected||view.followers?.map(x=>x.id)||[];
    const impacted=affects.length?"涉及分区 "+affects.join("、"):"没有需要同步的分区";
    const refs=view.refs?.length?"当前引用 "+view.refs.join("、")+"。移除后相应选择会停用。":"";
    show("预览变更",node("strong","",title),hint(impacted),hint(refs),
      line(spacer(),button("返回",back),button("确认变更",()=>run(async()=>{
        if(!view.check)throw Error("请重新获取预览。");
        await request(url,{...q,check:view.check});
        await reload("目录已更新");
      }),"primary")));
  };
  const apply=(label,body)=>action(label,async()=>{
    await change(rec,"egress",body);
    await reload("已更新 "+rec.id+" 的出口记录");
  });
  const top=line(node("strong","",current?modeName[current.mode]:(rec.egress?.pending?"等待选择":"未指定")),
    small(current?.effective?.name||"暂无有效选择"),spacer());
  if(rec.egress?.configured)top.append(action("查看观测",async()=>{
    const v=await change(rec,"egress/test");
    await chooseExit(rec,v.timedOut?"观测超时":!v.forwarder?"没有运行记录":v.health?.ok?"观测正常":"没有成功的观测");
  }));
  const controls=line();
  if(editable)controls.append(apply("跟随默认",{mode:"follow"}));
  if(editable||rec.state==="running"&&rec.egress?.configured)
    controls.append(apply("停用出口",{mode:"blocked"}));
  if(editable&&rec.egress)controls.append(button("清除选择",()=>{
    show("清除选择",hint("将 "+rec.id+" 改为直连状态。只改变本机测试记录。"),
      line(spacer(),button("返回",back),action("确认清除",async()=>{
        await change(rec,"egress/clear",{direct:true}); await reload("已清除");
      })));
  }));
  for(const src of cat.sources){
    const pick={source:src.id,name:src.name};
    const item=node("div","item",node("strong","",src.name),small(src.id));
    if(cat.default?.source===src.id)item.append(small("默认项"));
    if(src.kind==="manual"){
      if(editable)item.append(apply("选用",{mode:"pinned",...pick}));
      if(cat.default?.source!==src.id)
        item.append(action("设为默认",()=>preview("default",pick,"默认选择改为 "+src.name)));
      item.append(action("模拟检查",async()=>{
        const v=await request("/api/mihomo/test",{...pick,delay:12});
        await chooseExit(rec,src.name+" · "+(v.ok?"模拟可用（样例 "+v.delay+" ms）":"模拟不可用"));
      }));
    }
    item.append(action("移除",()=>preview("remove",{id:src.id,block:true},"移除 "+src.name)));
    list.append(item);
  }
  const name=field("添加合成名称","text","");
  name.el.placeholder="例如，示例甲";
  name.el.maxLength=24;
  show("出口管理 · "+rec.id,top,controls,...(note?[node("p","notice-inline",note)]:[]),
    hint(editable?"选择仅作用于当前分区。":"停止分区后可更换选择。"),
    node("h3","","共享目录"),list,hint("仅使用模拟标签。不会联网，不要填写地址、链接或凭据。"),
    name.box,line(button("返回详情",()=>details(rec)),spacer(),action("预览添加",()=>{
      const value=name.el.value.trim();
      if(!value)throw Error("请先填写示例名称。");
      return preview("add",{kind:"manual",name:value},"添加 "+value);
    })));
}

const memorySample={
  "current":"3221225472",
  "high":"2684354560",
  "pressure":"full avg10=1.00 avg60=10.00 avg300=2.50 total=26"
};
function memoryWarning(reading){
  if(!reading)return "";
  const {usedMB,highMB,fullAvg60}=reading;
  const valid=n=>Number.isInteger(n)&&n>=0;
  if(!valid(usedMB)||(highMB!==null&&!valid(highMB))||
     !Number.isFinite(fullAvg60)||fullAvg60<10||fullAvg60>100)return "";
  const gb=n=>(n/1024).toFixed(1)+" GB";
  const limit=highMB?"（上限 "+gb(highMB)+"）":"";
  return "已用 "+gb(usedMB)+limit+"。最近一分钟，所有程序同时等待内存的时间占 "+Math.round(fullAvg60)+"%。";
}
function drawMemory(box,rec){
  const active=rec?.role==="work"&&rec.state==="running";
  box.hidden=!active;
  const clear=box.querySelector(".memory-clear");
  if(clear)clear.disabled=!active||!rec.memoryNow;
  const warning=box.querySelector(".memory-pressure");
  const message=active?memoryWarning(rec.memoryNow):"";
  warning.hidden=!message;
  if(!message){
    warning.replaceChildren();
    warning.removeAttribute("title");
    return;
  }
  const advice="智能体更新或重装可能卡住。可关闭闲置程序，或停止工作区后在「资源」中调大内存。";
  const title="合成样本。"+message+advice;
  if(warning.title===title)return;
  warning.title=title;
  warning.replaceChildren(node("strong","","内存吃紧"),message);
  if(clear)warning.append(node("span","memory-advice",advice));
}
function memoryBox(rec,detail=false){
  const warning=node("span","memory-pressure");
  const box=node(detail?"div":"span",detail?"memory-sample":"");
  box.dataset.memoryFor=rec.id;
  if(detail){
    const apply=sample=>run(async()=>{
      await request("/lab/memory",{id:rec.id,sample});
      await refresh();
    });
    warning.setAttribute("role","status");
    box.append(node("div","item",node("strong","","内存样本"),
      button("模拟内存吃紧",()=>apply(memorySample)),
      button("清除样本",()=>apply(null),"memory-clear")),
      hint("合成数据仅在当前本机面板生效，不改变内存配额。"));
  }
  box.append(warning);
  drawMemory(box,rec);
  return box;
}
// A missing cache entry means that no observation is available yet. Only
// an explicit "absent" from the home reader means there was no file.
const bridgeReasons=new Map(Object.entries({
  "no-orca":"请检查会话通道是否开启并已配对。",
  "many-orca":"有多个 Orca 环境，暂时无法确定目标。",
  "bad-config":"微信桥配置无法读取。",
  "bad-worktree":"请检查配置中的工作树。",
  "bad-targets":"请检查智能体目标表。",
  "no-peers":"请在微信名单中添加私聊联系人或群。"
}));
function bridgeIndicator(rec){
  const s=rec?.wxbridge;
  if(rec?.role!=="comm"||rec.state!=="running"||!s)return null;
  const mark=(text,tone,title)=>({text,tone,title});
  if(s.state==="absent")return mark("微信桥没在跑","bad","还没有收到这个通讯区的状态文件。");
  if(s.state==="unknown")return mark("微信桥状态无法读取","idle","请核对状态文件格式和版本。");
  if(s.state==="diag")return mark("微信桥正在让出桌面","idle","诊断或校准结束后，微信桥会重新接管桌面。");
  if(s.state!=="off"&&s.age>90)return mark("微信桥没在跑","bad","最后一次状态更新在 "+Math.floor(s.age/60)+" 分钟前。");
  if(s.contactsBad&&(s.state==="running"||s.state==="paused"))
    return mark("微信名单读取异常","warn","微信桥只识别到一个联系人。请重新保存微信名单。");
  const why=bridgeReasons.get(s.why),extra=why?" "+why:"";
  switch(s.state){
    case "running":{
      const peers=[s.contacts>0?s.contacts+" 个微信号":"",s.groups>0?s.groups+" 个群":""].filter(Boolean);
      return mark("微信桥运行中","ok",peers.length?"已识别 "+peers.join("、"):"可以通过 /桥 查看状态。");
    }
    case "starting":return mark("微信桥启动中","idle","请稍后刷新。");
    case "paused":return mark("微信桥处于人工模式","warn","如需恢复收发，请切至自动模式。"+extra);
    case "off":return mark("微信桥已关闭","idle","请在详情中开启微信桥服务。");
    case "not-ready":return s.why==="no-peers"?mark("微信名单为空","warn",why):
      mark("微信桥未连接工作区","bad",why||"请检查通讯区和目标工作区的连接。");
    case "no-window":return mark("未找到微信窗口","bad","请检查通讯区桌面上的微信窗口。"+extra);
    case "logged-out":return mark("微信已掉线，等待扫码","bad","请在通讯区桌面重新登录微信。"+extra);
    case "needs-calibration":return mark("微信窗口需要校准","warn","请恢复窗口大小并检查五点校准。"+extra);
    case "wrong-chat":return mark("未能切换到主控会话","warn","请核对联系人名称与备注。"+extra);
    default:return null;
  }
}
function bridgeMode(rec){
  const s=rec?.wxbridge;
  if(rec?.role!=="comm"||rec.state!=="running"||!s)return null;
  const manual=typeof s.manual==="boolean"?s.manual:s.state==="paused";
  if(rec.components?.wxbridge===false||s.state==="off")
    return {manual,switchable:false,hint:"请先开启微信桥服务，再选择工作模式。"};
  const waiting=s.state==="absent"||s.state==="unknown"||s.age>90;
  return {manual,switchable:true,hint:waiting?"设置会保留，微信桥恢复运行后生效。":"切换约需 10 秒。"};
}
// The lab sends synthetic events directly to the selected allocation.
// A delayed desktop observation can neither grant nor revoke that access.
function labBridgeReady(status,comm,work,channel="direct"){
  return status.linked===true&&status.mode==="auto"&&
    comm?.role==="comm"&&comm.channels?.[channel]!==false&&comm.state==="running"&&comm.id===status.comm&&
    comm.components?.desktop!==false&&comm.components?.wxbridge!==false&&
    comm.targetValid!==false&&comm.target===status.work&&
    work?.role==="work"&&work.state==="running"&&work.id===status.work;
}
function bridgePill(mark){
  const pill=node("span","pill bridge-"+mark.tone,mark.text);
  pill.title=mark.title;
  return pill;
}
function drawBridgeDetail(box,rec){
  const mark=bridgeIndicator(rec),mode=bridgeMode(rec);
  const current=selected.comm===rec.id?selected.mode:null;
  const key=JSON.stringify([mark,mode,current,rec.modeRequest,rec.state]);
  if(key===box.dataset.display)return;
  box.dataset.display=key;
  if(!mark||!mode){
    box.replaceChildren(node("strong","","微信桥"),small(rec.state==="running"?"等待状态更新":"通讯区未运行"));
    return;
  }
  box.replaceChildren(bridgePill(mark),hint(mark.title));
  if(mode.switchable){
    const applied=current?current==="manual":mode.manual;
    const pending=rec.modeRequest;
    const manual=pending?pending==="manual":applied;
    const label=(applied?"人工模式":"自动模式")+(pending?" · 待切至"+(manual?"人工":"自动"):"");
    const toggle=button(manual?"切至自动":"切至人工",()=>update(async()=>{
      await eventCall("advance",{seconds:1});
      await change(rec,"wxbridge-mode",{mode:manual?"auto":"manual"});
      if(selected.comm===rec.id)await eventCall("mode-poll");
    },()=>details(get(rec.id))));
    const tip=applied?"人工模式暂停自动收发。":"操作微信前可以先切至人工模式。";
    box.append(node("strong","",current?"联调模式":"工作模式"),small(label),toggle,hint(tip+mode.hint));
  }else{
    box.append(hint(mode.hint));
  }
}
// The detail endpoint distinguishes the display state from the saved record.
// Keep every action tied to the list item. A poll cannot grant a new action.
async function readWorkspaceDetail(box){
  const id=box.dataset.workspaceFor,rec=get(id);
  const marker=Symbol();
  box.detailRequest=marker;
  const current=()=>dialog.open&&box.isConnected&&box.detailRequest===marker&&get(id)===rec;
  const status=box.querySelector("[data-workspace-state]");
  const bridge=box.querySelector("[data-bridge-detail]");
  const memory=box.querySelector("[data-memory-for]");
  const unavailable=message=>{
    status.textContent=message;
    if(bridge){
      delete bridge.dataset.display;
      bridge.replaceChildren(node("strong","","微信桥"),small("等待状态更新"));
    }
    if(memory)drawMemory(memory,null);
  };
  if(!rec||box.dataset.workspaceRole!==rec.role){
    if(current())unavailable("列表已变更，请关闭并刷新。");
    return;
  }
  let view;
  try{view=await request("/api/workspaces/"+id)}
  catch{
    if(current())unavailable("暂时无法读取显示状态，稍后会重试。");
    return;
  }
  if(!current())return;
  const saved=view?.record;
  if(view?.id!==id||view.role!==rec.role||saved?.id!==id||saved.role!==rec.role||
      saved.state!==rec.state||!["running","stopped","failed","destroyed"].includes(view.state)){
    unavailable("列表已变更，请关闭并刷新。");
    return;
  }
  let text=states[view.state];
  if(view.state==="failed"&&view.failedStep)text+=" · "+view.failedStep;
  if(view.state!==saved.state)text+=" · 保存的状态为"+(states[saved.state]||"未知")+"，操作按保存的状态提供。";
  if(status.textContent!==text)status.textContent=text;
  if(memory)drawMemory(memory,view);
  if(bridge){
    if(view.state===saved.state)drawBridgeDetail(bridge,view);
    else{
      delete bridge.dataset.display;
      bridge.replaceChildren(node("strong","","微信桥"),small("显示状态与记录不一致，请刷新核对。"));
    }
  }
}
function details(rec){
  const controls=node("div","");
  const modify=(title,path,body={})=>button(title,()=>update(()=>change(rec,path,body),()=>details(get(rec.id))));
  const row=(name,...buttons)=>controls.append(node("div","item",node("strong","",name),...buttons));
  controls.dataset.workspaceFor=rec.id;
  controls.dataset.workspaceRole=rec.role;
  const status=small("正在读取…");
  status.dataset.workspaceState="";
  status.setAttribute("role","status");
  row("显示状态",status);
  if(rec.state!=="destroyed"&&rec.channels?.comm===false){
    controls.append(hint("本机未启用通讯区，已有名单将保留。"));
  }else if(rec.state!=="destroyed"&&rec.targetValid===false){
    controls.append(hint("原工作区已拆除。即使编号相同，也需要拆除并重新创建此通讯区。"));
  }else if(rec.state!=="destroyed"){
    if(rec.role==="comm"){
      row("会话通道",small(rec.link.paired?"已配对":"未配对"),
        modify(rec.link.enabled?"关闭":"开启","orcalink",{on:!rec.link.enabled}));
      if(rec.link.enabled&&!rec.link.paired)row("恢复配对",modify("重新配对","orcalink",{on:true}));
      row("文件通道",small(rec.xfer.keyed?"已就绪":"未就绪"),
        modify(rec.xfer.enabled?"关闭":"开启","filelink",{on:!rec.xfer.enabled}));
      if(rec.xfer.enabled&&!rec.xfer.keyed)row("文件授权",modify("重新授权","filelink",{on:true}));
      const bridge=node("div","item bridge-detail");
      bridge.dataset.bridgeDetail=rec.id;
      controls.append(bridge);
      const edit=rec.channels?.direct===false?"编辑微信群":rec.channels?.group===false?"编辑联系人":"编辑联系人与群";
      row("微信名单",button(edit,()=>contacts(rec)));
      if(selected.comm!==rec.id)row("三区联调",button("选用此通讯区",()=>update(async()=>{
        await eventCall("use-comm",{id:rec.id});
        $("events").replaceChildren();
      })));
    }else{
      row("本地算力站",button("管理站点",()=>stations(rec)));
      if(rec.role==="work"&&rec.state==="running")controls.append(memoryBox(rec,true));
      for(const a of rec.agents||[]){
        const absent=a.state==="absent";
        const controls=[modify(absent?"安装":"更新","agents",{agent:a.id,action:absent?"install":"update"})];
        if(!absent)controls.push(modify("卸载","agents",{agent:a.id,action:"uninstall"}));
        row(a.id,small(({ok:"就绪",broken:"需修复",absent:"未安装"})[a.state]||a.state),...controls);
      }
      if(rec.setupVersion)row("智能体维护",modify("检查","agents",{agent:"all",action:"check"}),modify("修复","repair-agents"));
    }
    if(rec.state==="running")row("Orca 入口",button("查看启动记录",()=>run(()=>access(rec,false))));
    row("出口与访问",small(modeName[rec.egress?.mode]||(rec.egress?.pending?"等待选择":"未指定")),
      button("出口管理",()=>run(()=>chooseExit(rec))),button("访问预览",()=>run(()=>clientPreview(rec))));
    if(["running","stopped","failed"].includes(rec.state))
      row(roles[rec.role]+"端口",small(String(rec.port)),button("更换端口",()=>workspacePort(rec)));
    row("开放端口",small(rec.openPorts.length+" / 4"),button("编辑清单",()=>ports(rec)));
    row("区域",node("small","region-summary",regionSummary(rec.identity)));
    for(const [k,v] of Object.entries(rec.components)){
      row(({desktop:"桌面",rdp:"远程桌面入口",files:"文件服务",wxbridge:"微信桥服务"})[k]||k,
        small(v?"已开启":"已关闭"),modify(v?"关闭":"开启","components",{component:k,on:!v}));
    }
    if(rec.state==="stopped"||rec.state==="failed"){
      row("资源",button("区域与桌面",()=>language(rec)),button("调整配额",()=>resources(rec)));
      row("环境",modify("重新准备","setup"));
    }else row("资源",small("停止后可调整配额与区域"));
  }
  row("拆除",button(rec.homeKept?"释放编号":"拆除"+roles[rec.role],()=>remove(rec),"danger"));
  show(rec.name+" · "+rec.id,hint("组件状态与维护结果仅作用于本机测试记录。"),controls);
  readWorkspaceDetail(controls);
}
function metric(name,value,unit){
  const main=node("strong","",String(value));
  if(unit)main.append(" ",small(unit));
  return node("div","metric",small(name),main);
}
function displayMemory(mb){
  if(!knownCapacity(mb))return "未知";
  return mb>=1024?(mb/1024).toFixed(1)+" GB":Math.round(mb)+" MB";
}
function showCapacity(c){
  hostCapacity=c;
  const b=resourceBudget(c);
  const counts=knownCapacity(c?.running)&&knownCapacity(c.maxRunning);
  const work=counts?metric("运行中工作区",c.running,"/ "+c.maxRunning+" 套"):metric("运行中工作区","无法读取");
  if(counts){
    const count=Math.min(8,Math.floor(c.maxRunning));
    if(count){
      const slots=node("span","capacity-slots");
      slots.setAttribute("aria-hidden","true");
      for(let i=0;i<count;i++)slots.append(node("i",i<c.running?"on":""));
      work.append(slots);
    }
    if(knownCapacity(c.sharedRunning)&&c.sharedRunning>0&&knownCapacity(c.maxShared))
      work.append(small("另有通讯区 "+c.sharedRunning+" / "+c.maxShared));
  }
  if(hostChannels.note)work.append(small(hostChannels.note));
  const available=metric("可用内存",displayMemory(c?.memAvailableMB));
  const remaining=metric("工作区剩余内存",displayMemory(b?.remaining));
  if(b){
    available.append(small("可分配 "+displayMemory(b.allocatable)));
    remaining.append(small("工作区已占 "+displayMemory(b.committed)));
  }
  $("summary").replaceChildren(work,available,remaining);
}
function card(rec){
  const comm=rec.role==="comm", active=rec.state==="running";
  const head=node("div","meta",icon(rec.role),node("div","",node("h3","",rec.name||rec.id),small(rec.id+" · "+roles[rec.role])),
    spacer(),node("span","pill "+rec.state,states[rec.state]||rec.state));
  const stats=node("dl","");
  for(const [k,v] of [["处理器",rec.cpus+" 核"],["内存",rec.memoryMB+" MiB"],["端口",rec.port]])
    stats.append(node("div","",node("dt","",k),node("dd","",String(v))));
  let note;
  if(rec.state==="destroyed")note="目录已保留，编号仍占用。";
  else if(rec.channels?.comm===false)note="本机未启用通讯区，已有名单将保留。";
  else if(rec.targetValid===false)note="原工作区已拆除，请重建通讯区。";
  else if(comm)note="目标 "+rec.target+" · 会话"+(rec.link.paired?"已配对":"未配对")+" · 文件"+(rec.xfer.keyed?"已授权":"未授权");
  else note="通讯区 "+(rec.linkedFrom.join("、")||"未连接")+" · 本地算力站 "+(inventory(rec)?.stations?.length||0)+" 台";
  const actions=line();
  if(rec.state!=="destroyed"&&rec.targetValid!==false&&rec.channels?.comm!==false){
    actions.append(button(active?"停止":"启动",()=>update(()=>change(rec,active?"stop":"start"))));
    actions.append(button(comm?"微信名单":"本地算力站",()=>comm?contacts(rec):stations(rec)));
    if(comm&&active)actions.append(button(selected.comm===rec.id?"五点校准":"切换并校准",()=>run(async()=>{
      if(selected.comm!==rec.id){
        await eventCall("use-comm",{id:rec.id});
        await refresh();
      }
      await calibrateChat(rec);
    })));
  }
  actions.append(spacer(),button("详情",()=>details(rec)));
  const summary=node("p","",note);
  if(!comm||active){
    const status=node("span","");
    status.dataset.badgeFor=rec.id;
    drawBadge(status,rec);
    summary.append(status);
    if(!comm&&active)summary.append(memoryBox(rec));
    if(!comm&&["stopped","failed"].includes(rec.state)){
      const b=resourceBudget(hostCapacity);
      if(b&&knownCapacity(rec.memoryMB)&&rec.memoryMB>b.remaining)
        summary.append(node("span","resource-start","启动需要 "+rec.memoryMB+" MiB，当前余量 "+b.remaining+" MiB。请先停止其他工作区。"));
    }
  }
  return node("article","",head,stats,summary,actions);
}
function drawBadge(status,rec){
  const mark=bridgeIndicator(rec);
  const badge=mark?bridgePill(mark):stationBadge(rec);
  status.replaceChildren(...(badge?[node("br",""),badge]:[]));
}
// Refresh just the readings. No dialog, selection, work queue or editable
// inventory is replaced by an asynchronous response for a different tab.
let badgeTimer,watching=false;
async function watchBadges(){
  if(watching)return;
  clearTimeout(badgeTimer);
  if(document.hidden)return;
  let wait=5000;
  watching=true;
  const shown=items;
  const editor=dialog.open&&content.querySelector("form");
  const active=()=>!document.hidden&&!busy&&items===shown;
  try{
    if(!active())return;
    const list=await request("/api/workspaces");
    if(!active())return;
    if(editor?.isConnected&&dialog.open)editor.syncCommTargets?.(list);
    for(const status of $("cards").querySelectorAll("[data-badge-for]")){
      const record=list.find(r=>r.id===status.dataset.badgeFor);
      const current=get(status.dataset.badgeFor);
      if(!current||record?.role!==current.role)status.replaceChildren();
      else{
        drawBadge(status,record);
        if(record.role==="comm")current.wxbridge=record.wxbridge;
      }
    }
    for(const box of $("cards").querySelectorAll("[data-memory-for]")){
      const record=list.find(r=>r.id===box.dataset.memoryFor);
      drawMemory(box,record);
      // Opening details after this poll should show the same sample as the card.
      const current=get(box.dataset.memoryFor);
      if(current)current.memoryNow=box.hidden?null:record.memoryNow;
    }
    const detail=dialog.open&&content.querySelector("[data-workspace-for]");
    if(detail&&active())await readWorkspaceDetail(detail);
    const target=stationDetails;
    if(target?.box.isConnected&&dialog.open){
      const view=await request("/api/workspaces/"+target.rec.id+"/compute");
      if(active()&&dialog.open&&stationDetails===target&&target.box.isConnected)renderStationReport(target.box,view);
    }
  }catch{
    wait=8000;
  }finally{
    watching=false;
    if(!document.hidden)badgeTimer=setTimeout(watchBadges,wait);
  }
}
document.addEventListener("visibilitychange",()=>{
  clearTimeout(badgeTimer);
  if(!document.hidden)watchBadges();
});
function render(){
  const shown=items.filter(x=>kind==="all"||kind===x.role);
  $("total").textContent=shown.length+" 套";
  for(const b of $("filters").children)b.setAttribute("aria-pressed",String(kind===b.dataset.kind));
  $("cards").replaceChildren(...shown.map(card));
  if(!shown.length&&kind==="comm"&&!hostChannels.comm){
    $("cards").append(node("div","empty",hint(hostChannels.note)));
    return;
  }
  if(!shown.length)$("cards").append(node("div","empty",icon(kind),node("h3","","还没有"+(roles[kind]||"工作区")),
    hint(hostChannels.comm?"先创建工作区，再创建与它连接的通讯区。":"本机未启用通讯区，可以先创建工作区。"),
    button("＋ 创建"+(roles[kind]||"工作区"),()=>create(kind==="all"?"work":kind),"primary")));
}

function outputRestriction(status,comm,work){
  if(comm?.channels?.direct===false)return "当前主机未启用私聊，无法演示工作区出件。";
  if(!labBridgeReady(status,comm,work))
    return "请启动两个分区和微信桥，并开启会话通道。";
  if(status.mode!=="auto"||comm.contacts?.length!==1||comm.contacts[0].name!=="主控")
    return "工作区出件示例需要自动模式，且私聊联系人只有「主控」。";
  if(!status.files)return "请在通讯区详情中开启文件通道。";
  if(status.pending!==0||status.notices)return "请先处理待确认的消息。";
  return "";
}
const bridgeStates = new Map(Object.entries({
  starting:"启动中",running:"运行中",paused:"已暂停",off:"已关闭",diag:"诊断中",
  "no-window":"未找到窗口","logged-out":"已掉线","needs-calibration":"需要校准窗口",
  "wrong-chat":"未切到目标会话","not-ready":"工作区未连接",crashed:"运行中断"
}));
const bridgeNotes = new Map(Object.entries({
  "send-failed":"消息未发出","send-unsure":"消息送达待核实","send-dropped":"收件人已移除",
  "lost-alignment":"聊天记录未对齐","handle-error":"消息处理异常","contacts-bad":"名单读取异常",
  "loop-error":"轮询异常","disk-low":"通讯区可用空间不足",restarted:"处理消息时曾中断"
}));
let bridgeRequest=0;
async function readBridgeStatus(){
  const panel=$("bridgeStatus"), data=$("bridgeData"), stamp=$("bridgeUpdated"), reload=$("bridgeRefresh");
  const serial=++bridgeRequest, comm=get(selected.comm);
  data.replaceChildren();
  stamp.textContent="";
  if(!comm||panel.hidden||!panel.open)return;
  reload.disabled=true;
  data.textContent="正在读取微信桥状态…";
  try{
    const snapshot=await eventCall("bridge-status");
    if(serial!==bridgeRequest||selected.comm!==comm.id)return;
    if(snapshot.action!=="bridge-status"||snapshot.contacts==null)throw Error();
    const queues=Object.entries(snapshot.queued||{}).map(([agent,count])=>
      agent.replace(/^(\d+)-/,"会话 $1 · ")+" "+count+" 条");
    const notes=(snapshot.notes||[]).map(code=>bridgeNotes.get(code)||"未识别的问题");
    const stats=node("dl","");
    for(const [label,value] of [
      ["轮询状态",bridgeStates.get(snapshot.state)||"未知"],
      ["处理模式",snapshot.manual?"人工":"自动"],
      ["当前智能体",snapshot.current||"未选择"],
      ["私聊联系人",snapshot.contacts+" 人"],
      ["群聊",snapshot.groups+" 个"],
      ["待发回",snapshot.sendq+" 条"]
    ])stats.append(node("div","",node("dt","",label),node("dd","",value)));
    data.replaceChildren(stats,
      node("p","","排队消息 · "+(queues.join("、")||"暂无")),
      node("p",notes.length?"":"hint","最近问题 · "+(notes.join("、")||"暂无")));
    stamp.textContent=comm.name+" · "+(snapshot.updated_at
      ?"上次轮询 "+new Date(snapshot.updated_at*1000).toLocaleString("zh-CN",{hour12:false})
      :"尚无轮询记录，刷新只读取当前状态");
  }catch{
    if(serial===bridgeRequest)data.textContent="暂时无法读取微信桥状态，请刷新重试。";
  }finally{
    if(serial===bridgeRequest)reload.disabled=false;
  }
}
$("bridgeStatus").ontoggle=readBridgeStatus;
$("bridgeRefresh").onclick=readBridgeStatus;
$("bridgePoll").onclick=()=>run(async()=>{
  const tick=await eventCall("bridge-poll");
  await refresh();
  if(tick.heartbeat_error)notify("轮询已保存，未能写入心跳目录。");
  else notify(tick.result==="waiting"?"微信桥仍在等待下一轮。":"已推进 10 秒，管理卡片按缓存周期更新。");
});
async function refresh(){
  clearDownloads();
  const [{capacity:c,features},records,status]=await Promise.all([
    request("/api/host"),request("/api/workspaces"),eventCall("status")
  ]);
  hostChannels=panelChannels(features);
  const list=records.map(channelView);
  if(selected.comm&&(selected.comm!==status.comm||selected.allocation!==status.allocation||
    selected.work!==status.work||selected.files&&!status.files||selected.mode==="auto"&&status.mode!=="auto"||
    get(selected.comm)?.contacts?.[0]?.name!==list.find(x=>x.id===status.comm)?.contacts?.[0]?.name||
    JSON.stringify(get(selected.comm)?.groups)!==JSON.stringify(list.find(x=>x.id===status.comm)?.groups))){
    $("events").replaceChildren();
  }
  items=list;
  selected=status;
  showCapacity(c);
  if(dialog.open)content.querySelector("form")?.syncCommTargets?.(list);
  render();
  const detail=dialog.open&&content.querySelector("[data-workspace-for]");
  if(detail)await readWorkspaceDetail(detail);
  const comm=get(status.comm), work=get(status.work);
  $("bridgeStatus").hidden=!comm;
  if(!comm)$("bridgeStatus").open=false;
  readBridgeStatus();
  const slot=inventory(work)?.stations?.find(s=>s.slot===status.slot);
  const ownerOff=inventory(work)?.localTaskDisabled?.includes(status.slot);
  const ready=slot?.online&&!slot.paused&&!slot.expired&&!ownerOff&&inventory(work)?.taskEnabled;
  const direct=labBridgeReady(status,comm,work);
  const group=labBridgeReady(status,comm,work,"group");
  const step=(label,name,ok)=>node("div","node"+(ok?" online":""),small(label),node("strong","",name||"未选择"));
  $("route").replaceChildren(
    step("微信通讯区",comm?.name,direct||group),
    step("隔离工作区",work?.name,work?.state==="running"),
    step("算力站",slot?.label||"未登记",ready)
  );
  const blocked=!hostChannels.comm?hostChannels.note:
    !comm?"先创建工作区，登记本地算力站，再创建与它配对的通讯区。":
    !status.linked?"请启动两个分区并在通讯区详情中开启会话通道。":
    status.mode!=="auto"?"请在通讯区详情中切至自动模式。":
    !(direct||group)?"请检查通讯区的桌面、微信桥服务和目标工作区。":
    work?.computeDisabled?"当前主机配置未启用算力站。":
    !slot?"请在工作区的「本地算力站」中勾选一台站点。":
    slot.expired?"当前站点已到期，请先续期。":
    !slot.online?"当前电脑离线，请在「电脑设置」中重连并确认上线。":
    slot.paused?"当前电脑已暂停，请在「电脑设置」中取消暂停。":
    ownerOff?"请在「"+slot.slot+" 号电脑设置」中勾选「固定任务」。":
    !inventory(work)?.taskEnabled?"固定任务已停用，请在「本地算力站」中恢复任务授权。":"";
  const pending=status.pending+(status.notices||0);
  const reason=blocked||(!direct||!comm?.contacts?.length?"请在微信名单中添加私聊联系人。":"");
  const groupReason=blocked||(!group||!comm?.groups?.length?"请在通讯区的微信名单中添加群和成员。":"");
  const waiting="有未确认的任务或答复，请先查看待处理记录。";
  const groupOnly=hostChannels.group&&!hostChannels.direct;
  const privateButtons=["dispatch","run","zip","join","workspaceOutput"];
  for(const id of privateButtons)$(id).hidden=!hostChannels.direct;
  $("groupRun").hidden=!hostChannels.group||(!groupOnly&&!comm?.groups?.length);
  $("groupRun").disabled=!!groupReason||!!pending;
  $("groupRun").title=groupReason||(pending?waiting:"选择群和发话成员，模拟点名小号。");
  $("guide").textContent=groupOnly?
    groupReason||(pending?waiting:"本机仅启用群聊。选择「群聊自检」模拟点名小号，结果将以文字回到原群。"):
    reason||(pending?waiting:"以「"+comm.contacts[0].name+"」的身份模拟私聊。"+
      (status.files?"可打包两份附件，或按门店合并销量和区域表。":"打包和合表需在通讯区详情中开启文件通道。"));
  $("dispatch").disabled=!direct||!comm?.contacts?.length;
  $("review").hidden=!pending;
  $("review").textContent="待处理 "+pending+" 条";
  $("run").disabled=!!reason||!!pending;
  $("join").disabled=$("zip").disabled=!!reason||!status.files||!!pending;
  const restriction=hostChannels.direct?outputRestriction(status,comm,work):reason;
  $("workspaceOutput").disabled=!!restriction;
  $("workspaceOutput").title=restriction||"生成示例报告，模拟两次轮询和附件送达。";
  return showDownloads(status,comm);
}
// The contact list stores a bare group name. A synthetic chat header
// includes the bot and the rostered speakers, never a real head count.
function groupHeader(group){
  return group.name+"("+(group.members.length+1)+")";
}
function deliveryHeader(peer){
  const group=get(selected.comm)?.groups?.find(g=>g.name===peer);
  return group?groupHeader(group):peer;
}
function groupSelfCheck(){
  const route=selected, rooms=get(route.comm)?.groups;
  if($("groupRun").disabled||!rooms?.length)return;
  const nick=value=>value.replace(/^[@＠]+/u,"").trim();
  const room=field("微信群","select",rooms.length===1?rooms[0].name:"",
    [["","请选择群聊"],...rooms.map(g=>[g.name,g.name])]);
  const person=field("发话成员","select","");
  const sample=node("p","hint");
  sample.setAttribute("role","status");
  const current=()=>rooms.find(g=>g.name===room.el.value);
  const speakers=g=>(g?.members||[]).map(nick).filter(n=>n&&n.toLowerCase()!==nick(g.self).toLowerCase());
  const start=button("发送模拟自检",()=>run(async()=>{
    const group=current(),sender=person.el.value;
    if(!speakers(group).includes(sender))return;
    // A dialog can outlive an allocation or a roster edit in another tab.
    // Check again before advancing time, sending or acknowledging anything.
    start.disabled=room.el.disabled=person.el.disabled=true;
    try{
      await refresh();
      if(!dialog.open||!sample.isConnected)return;
      const live=get(selected.comm)?.groups?.find(g=>g.name===group.name);
      if(!route.allocation||selected.allocation!==route.allocation||selected.comm!==route.comm||
         selected.work!==route.work||selected.slot!==route.slot||$("groupRun").disabled||
         JSON.stringify(live)!==JSON.stringify(group)){
        dialog.close();
        throw Error("群名单、配属或站点状态有变化，请重新选择。");
      }
      dialog.close();
      await exercise("自检",{group, sender, self:nick(group.self)});
    }finally{
      room.el.disabled=false;
      person.el.disabled=!speakers(current()).length;
      preview();
    }
  }),"primary");
  function preview(){
    const group=current(),sender=person.el.value;
    start.disabled=!sender||!group;
    sample.textContent=group&&person.el.disabled?"群里没有可发话的成员。请在微信名单中添加小号以外的成员。":
      start.disabled?"仅名单中的成员可以点名小号。群内只回文字。":
      "「"+sender+"」在「"+group.name+"」中发言　@"+nick(group.self)+" 请检查电脑状态";
  }
  function members(){
    const names=speakers(current());
    person.el.replaceChildren(new Option("请选择成员",""),...names.map(name=>new Option(name,name)));
    person.el.value=names.length===1?names[0]:"";
    person.el.disabled=!names.length;
    preview();
  }
  room.el.onchange=members;
  person.el.onchange=preview;
  members();
  show("群聊自检",node("div","stack group-trial",room.box,person.box,sample,
    hint("通过当前工作区向 "+route.slot+" 号算力站发起自检。只使用合成消息，不访问真实微信。"),
    line(spacer(),button("取消",()=>dialog.close()),start)));
}

// Reproduce the local chat confirmation check. The evidence is generated
// from this single demo recipient; nothing touches a real chat window.
async function confirmSynthetic(out,title){
  const delivery=out.parts.map(text=>{
    const before=[{side:"L",text:"前文"}];
    return {title,before,checks:[{after:[...before,{side:"R",text}]}]};
  });
  if(out.attachment)delivery.push({title,checks:[{changed:true,cleared:true}]});
  for(const [position,evidence] of delivery.entries()){
    const part={id:out.id,index:(out.index||0)+position,delivery:[evidence]};
    let result=await eventCall("drain",part);
    if(result.status==="wait"&&result.delay_ms>0){
      await eventCall("advance",{seconds:Math.ceil(result.delay_ms/1000)});
      result=await eventCall("drain",part);
    }
    if(result.status!=="sent"||result.done!==(position===delivery.length-1))
      throw Error("未能核对模拟送达画面，请查看调度状态。");
  }
}

function inspectDispatch(){
  const comm=get(selected.comm);
  if(!comm?.contacts?.length)return;
  const title=comm.contacts[0].name;
  const result=node("div","dispatch-result");
  result.setAttribute("aria-live","polite");
  const query=command=>button(command,()=>run(async()=>{
    const before=await eventCall("status");
    if(before.comm!==selected.comm||before.allocation!==selected.allocation)throw Error(failures.STALE_ROUTE);
    const r=await eventCall("message",{message:{id:crypto.randomUUID(),title,side:"L",text:command}});
    if(r.action!=="reply"||r.to!==title)throw Error("未收到当前主控的查询结果。");
    // The command now has a durable text receipt. Simulate delivery only
    // for this exact reply in an otherwise empty queue. Never consume a
    // previously pending item, even if the rendered text happens to match.
    let confirmed=false;
    try{
      if(!before.pending&&!before.notices&&before.mode==="auto"&&r.text){
        const next=await eventCall("dispatch-peek");
        if(next.action==="notice"&&next.kind==="reply"&&next.to===title&&!next.request&&
           !next.attachment&&!next.file&&next.parts?.length===1&&next.parts[0]===r.text){
          await confirmSynthetic(next,title);
          confirmed=true;
        }
      }
    }finally{await refresh()}
    result.replaceChildren(small(command+" · "+title),node("p","",r.text));
    if(!confirmed)result.append(small("请在待处理记录中核对尚未确认的答复。"));
  }));
  show("微信调度状态",
    hint("以「"+title+"」的身份发送合成查询。仅展示本机记录，未接入真实终端。"),
    line(query("/列表"),query("/状态"),query("/模型"),query("/桥"),...(selected.files?[query("/文件"),query("/取")]:[])),
    ...(comm.groups?.length?[line(...comm.groups.map(g=>query("/状态 "+g.name)))]:[]),
    result);
}
$("dispatch").onclick=inspectDispatch;

function clearDownloads(){
  $("downloads").replaceChildren();
  $("downloads").hidden=true;
}

// Keep only receipt metadata in the page. Each click rechecks the original
// route and recipient against the pending delivery, including after restart.
async function showDownloads(route,comm){
  const peer=comm?.contacts?.[0]?.name;
  if(!peer||!route.files||!route.linked||route.mode!=="auto"||!route.allocation)return;
  const box=$("downloads");
  const read=id=>request("/lab/download",{peer,id},route.comm,route.allocation);
  const current=()=>selected===route&&get(route.comm)?.contacts?.[0]?.name===peer;
  let list;
  try{list=(await read()).items}
  catch{
    if(current()){
      box.replaceChildren(hint("暂时无法核对待保存文件，请检查通信区和文件授权后刷新。"));
      box.hidden=false;
    }
    return;
  }
  if(!current()||!list.length)return;
  box.replaceChildren(node("strong","","「"+peer+"」待保存的算力成果 · "+list.length+" 份"),
    hint("先下载并检查本机文件，再点「模拟确认」。确认后将结束本次领取，无法再次下载。"));
  const act=(item,confirm)=>run(async()=>{
    if(!current())throw Error(failures.STALE_ROUTE);
    try{
      const out=await read(item.id);
      if(!current()||out.to!==peer||out.id!==item.id||out.kind!==item.kind||
        out.name!==item.name||out.size!==item.size||out.attachment?.name!==item.name)
        throw Error("待保存文件已变更，请刷新。");
      if(confirm){
        await confirmSynthetic(out,peer);
        notify("已模拟确认「"+item.name+"」送达。");
      }else{
        const bytes=Uint8Array.from(atob(out.attachment.data),c=>c.charCodeAt(0));
        if(bytes.length!==item.size)throw Error("附件大小与回执不一致。");
        const link=document.createElement("a");
        link.download=item.name;
        link.href=URL.createObjectURL(new Blob([bytes],{type:item.kind==="zip"?"application/zip":"text/csv;charset=utf-8"}));
        try{link.click()}finally{setTimeout(()=>URL.revokeObjectURL(link.href),30000)}
        notify("已请求下载。请检查本机文件，保存成功后再模拟确认。");
        return;
      }
    }catch(e){
      clearDownloads();
      throw e;
    }
    await refresh();
  });
  for(const item of list){
    box.append(line(node("strong","",item.name),small(item.size+" 字节"),spacer(),
      button(item.kind==="zip"?"下载示例 ZIP":"下载汇总 CSV",()=>act(item,false),"primary"),
      button("模拟确认",()=>act(item,true))));
  }
  box.hidden=false;
  return list;
}

async function exerciseOutput(){
  // Refreshing may reveal a newly created pair with the same two IDs.
  // The click belongs only to the allocation shown before this refresh.
  const {comm,work,allocation}=selected;
  await refresh();
  if(!allocation||selected.allocation!==allocation||selected.comm!==comm||selected.work!==work)
    throw Error("通讯区已切换或重新创建，未发送报告。请核对刷新后的通讯区和联系人。");
  if($("workspaceOutput").disabled)
    throw Error("出件条件已变化，请检查当前配置。");
  const events=$("events"), name="示例报告.txt", data=btoa("report-"+crypto.randomUUID());
  const log=text=>events.append(node("li","",text));
  $("notice").hidden=true;
  events.replaceChildren();
  $("groupRun").disabled=$("run").disabled=$("join").disabled=$("zip").disabled=$("workspaceOutput").disabled=true;
  try{
    const result=await eventCall("workspace-output",{output:{action:"put",name,data}});
    if(result.action!=="workspace-output")throw Error("示例报告未进入工作区。");
    log(get(work).name+" 已生成「"+name+"」。");
    for(let i=0;i<2;i++){
      const step=await eventCall("advance",{seconds:10});
      if(step.action!=="flushed")throw Error("未完成出件轮询。");
    }
    log("已模拟两次轮询，间隔 10 秒。");
    const out=await eventCall("dispatch-peek");
    if(out.action!=="notice"||out.kind!=="output"||out.to!=="主控"||!out.id?.startsWith("notice-")||
       out.file?.status!=="queued"||!Array.isArray(out.parts)||out.parts.length!==0||
       out.attachment?.name!==name||out.attachment.data!==data)
      throw Error("当前回执与示例报告不匹配，已保留待确认。");
    await confirmSynthetic(out,"主控");
    log("已核对报告内容，并模拟确认「主控」收到附件。");
  }catch(e){
    log("出件中止。"+e.message);
    if(e.message===failures.STALE_ROUTE)notify(e.message);
  }finally{await refresh()}
}

// This preview accepts only the two rows of the built-in synthetic report.
// It reads the delivered CSV, not the station's earlier terminal summary.
function joinedSales(bytes){
  const data=new TextDecoder("utf-8",{fatal:true}).decode(bytes).trimEnd().split(/\r?\n/);
  const [header,...rows]=data;
  if(header!=="区域,合计"||rows.length!==2||!rows.includes("东区,15")||!rows.includes("西区,2"))
    throw Error("返回的分组或合计与两张示例表不符。");
  const table=node("table","join-result");
  table.setAttribute("aria-label","按区域汇总的销量");
  for(const [i,row] of data.entries()){
    const tag=i===0?"th":"td";
    table.append(node("tr","",...row.split(",").map(value=>node(tag,"",value))));
  }
  return table;
}

async function exercise(task,room,resume){
  const events=$("events");
  const log=text=>events.append(node("li","",text));
  const requireStep=(ok,why)=>{if(!ok)throw Error(why)};
  const comm=get(selected.comm),peer=room?room.group.name:comm?.contacts?.[0]?.name;
  if(!peer||room&&task!=="自检")throw Error("当前会话不支持此任务。");
  const title=room?groupHeader(room.group):peer;
  const send=fields=>eventCall("message",{message:{id:crypto.randomUUID(),title,side:"L",...fields}});
  const join=task==="表格查询", files=join||task==="ZIP打包";
  $("notice").hidden=true;
  events.replaceChildren();
  $("groupRun").disabled=$("run").disabled=$("join").disabled=$("zip").disabled=$("workspaceOutput").disabled=true;
  try{
    let q,started;
    if(resume){
      requireStep(resume.peer===peer&&resume.slot===selected.slot&&resume.member===(room?.sender||"")&&
        task===resume.task,"原任务的站号或收件人已改变，请重新查看。");
      q={id:resume.id};
      log("继续「"+peer+"」在 "+resume.slot+" 号站的原任务 "+q.id+"。");
    }else{
      await eventCall("advance",{seconds:5});
      if(files){
        const samples=join?[
          ["销量.csv","门店,件数\n甲,4\n乙,2\n甲,3\n丙,8\n丁,6\n"],
          ["门店.json",JSON.stringify([{门店:"甲",区域:"东区"},{门店:"乙",区域:"西区"},{门店:"丙",区域:"东区"}])]
        ]:[["清单.csv","item,qty\nbox,5\n"],["说明.txt","Claude-Study demo\n"]];
        for(const [name,body] of samples){
          const data=btoa(String.fromCharCode(...new TextEncoder().encode(body)));
          const ack=await send({attachment:{name,data}});
          requireStep(ack.action==="buffer"&&ack.inbound?.name,"附件未传入隔离区，请检查文件授权。");
          log("隔离区收到 "+ack.inbound.name+"，等待补充说明。");
        }
        await send({text:join?"请按门店匹配区域，汇总各区销量":"请把这两份材料打包"});
        const flushed=await eventCall("advance",{seconds:4});
        q=flushed.items[0];
      }else if(room){
        q=await send({sender:room.sender,text:"@"+room.self+" 请检查电脑状态"});
        requireStep(q.action==="forward"&&q.peer===peer&&q.comm===selected.comm&&q.work===selected.work&&
          q.position===1&&q.body===room.sender+"：请检查电脑状态"&&q.attachments===0,
          "群消息未转交，请检查发话成员、点名和群内频率限制。");
      }else q=await send({text:"请检查电脑状态"});
      requireStep(q?.action==="forward","消息未转交，请检查联系人和会话状态。");
      if(room)log(comm.name+" 收到「"+room.sender+"」在「"+peer+"」中点名 @"+room.self+" 的自检请求。");
      else log(comm.name+" 收到「"+peer+"」的"+(join?"两份表格和汇总请求。":files?"两份附件和打包请求。":"自检请求。"));
      log(get(q.work).name+" 将请求分配给 "+q.agent+" 会话。");
      const receipt=await eventCall("dispatch-peek");
      requireStep(receipt.action==="notice"&&receipt.kind==="ack"&&receipt.to===peer&&receipt.request===q.id&&
        (!room||!receipt.attachment&&receipt.parts?.[0]?.startsWith(room.sender+"：")),"未匹配到任务的开始回执。");
      await confirmSynthetic(receipt,title);
      log("已核对开始回执 "+receipt.parts.join(" "));
    }
    if(!resume||resume.phase==="start"){
      started=await eventCall("assistant",{id:q.id,assistant:{}});
      requireStep(started.next==="wait"&&started.can_compute,"隔离区助手没有确认收到本次任务。");
      const model=started.choice.model||"默认模型";
      log("隔离区模拟助手已"+(started.steps.includes("create")?"新建":"复用")+"会话，使用 "+model+"。");
    }
    const compute={id:q.id,task,mode:"background"};
    if(join)compute.params=["SELECT 区域, sum(件数) AS 合计 FROM 表1 JOIN 表2 USING (门店) GROUP BY 区域"];
    // Stop at the first unfinished step. Neither a page reload nor a
    // changed station justifies replaying an accepted submission.
    let result;
    if(resume?.phase==="wait")result={action:"submitted",job:resume.job,slot:resume.slot};
    else if(resume?.phase!=="finish")result=await eventCall("compute",compute);
    // A wait receipt only describes the collection step. Keep the actual
    // upload and submission trace as well as the intervening jobs call.
    const trace=[...(result?.requests||[])];
    if(result?.action==="submitted"){
      const list=await eventCall("jobs");
      const entry=list.jobs.find(v=>v.id===result.job&&v.task===task);
      requireStep(entry&&list.slot===result.slot,"任务已提交，站点列表里没有对应的编号。");
      const states={queued:"排队中",running:"执行中",cancelling:"取消中",done:"已完成",failed:"失败",cancelled:"已取消"};
      log("已核对站端任务 "+entry.id+" · "+task+" · "+states[entry.state]+"。");
      const received=await eventCall("wait",{id:entry.id});
      requireStep(received.job===entry.id&&received.id===q.id&&received.slot===list.slot,"领取的结果与原任务不匹配。");
      trace.push("jobs",...(received.requests||[]));
      result=received;
    }
    requireStep(result?["completed","failed"].includes(result.action):resume?.phase==="finish","未收到算力站结果。");
    const runtime=await eventCall("runtime-status");
    if(runtime.assistant?.connected)log("隔离区的本机模拟助手已连接，当前进程累计提交 "+runtime.assistant.stats.submissions+" 次。");
    if(runtime.transfer?.connected)log("工作区文件进程已连接。");
    const station=runtime.stations.find(v=>v.slot===(result?.slot||resume?.slot));
    if(station?.process&&station.connected)log("已连接独立算力站进程 · "+station.slot+" 号站。");
    if(files&&runtime.files?.disk)log("临时文件通道已核对 · 入件 "+runtime.files.in+" 份，待领取的站端文件 "+runtime.files.results+" 份。");
    const finished=await eventCall("assistant",{id:q.id,assistant:{use_result:true}});
    requireStep(finished.next==="completed"&&(!started||finished.handle===started.handle)&&
      (!resume||finished.id===q.id),"助手未取回本次算力结果。");
    if(result?.region)log("算力站已收到工作区设置 "+result.region.timezone+" · "+result.region.locale+"。");
    if(result?.action==="completed")log("算力站 "+result.slot+" 号完成"+task+"，调用顺序为 "+trace.join(" → ")+"。");
    await eventCall("advance",{seconds:3});
    const out=await eventCall("dispatch-peek");
    requireStep(out.action==="outbox"&&out.request===q.id&&out.to===peer&&
      (!room||!out.file&&!out.attachment&&out.parts?.[0]?.startsWith(room.sender+"：")),"回执与请求不匹配，已保留待确认。");
    let preview,report;
    if(join&&(result?.action==="completed"||!result&&out.attachment)){
      requireStep(out.attachment?.name===out.file?.name&&out.attachment?.data&&out.file?.status==="queued",
                  "尚未收到可核对的 CSV，回执已保留。");
      report=Uint8Array.from(atob(out.attachment.data),c=>c.charCodeAt(0));
      requireStep(report.length===out.file.size,"附件大小与回执不一致。");
      preview=joinedSales(report);
    }
    if(!join||!preview){
      requireStep(!out.attachment,"附件尚待保存，请查看待处理记录。");
      await confirmSynthetic(out,title);
    }
    if(!result&&files&&!out.file){
      log("已核对原任务的文字答复。"+out.parts.join(" "));
      return;
    }
    if(result?.action==="failed"){
      log("任务未完成，已确认失败回执。"+out.parts.join(" "));
      return;
    }
    if(join){
      log(node("div","","已核对汇总结果。丁店没有匹配的区域，未计入合计。请下载 CSV 后模拟确认。",preview));
    }else if(files){
      const claim=await send({text:"/取 "+out.file.name});
      requireStep(claim.receipt&&claim.attachment?.name===out.file.name,"没有取到本次打包结果。");
      log("已取回「"+out.file.name+"」。请下载 ZIP 后模拟确认。");
    }else log("已模拟确认给"+(room?"群":"")+"「"+peer+"」的回执。"+out.parts.join(" "));
  }catch(e){
    log("联调中止。"+e.message);
    if(e.message===failures.STALE_ROUTE)notify(e.message);
  }finally{await refresh()}
}
function reviewTrial(status){
  const trial=status.trial;
  const who=trial.member?"「"+trial.member+"」在「"+trial.peer+"」":"「"+trial.peer+"」";
  const step={start:"尚未启动助手",compute:"尚未提交算力任务",wait:"任务已提交，将按原编号取回结果",finish:"算力结果已取回，只需交给助手答复"};
  const go=button("继续原任务",()=>run(async()=>{
    // A second tab may already have finished this exact request.
    await refresh();
    if(status.comm!==selected.comm||status.work!==selected.work||status.allocation!==selected.allocation||
       selected.slot!==trial.slot||JSON.stringify(selected.trial)!==JSON.stringify(trial)){
      dialog.close();
      throw Error("原任务、站点或配属已变化，请重新查看待处理记录。");
    }
    const comm=get(selected.comm),group=comm.groups?.find(g=>g.name===trial.peer);
    if(trial.member&&!group||!trial.member&&comm.contacts?.[0]?.name!==trial.peer)
      throw Error("原会话已变化，请核对微信名单。");
    dialog.close();
    await exercise(trial.task,trial.member?{group,sender:trial.member}:undefined,trial);
  }),"primary");
  go.disabled=status.slot!==trial.slot;
  show("继续待处理任务",hint(who+" · "+trial.slot+" 号站 · "+trial.task),
    node("p","",step[trial.phase]+"。"),small(trial.id+(trial.job?" · "+trial.job:"")),
    ...(go.disabled?[hint("请先在工作区的「本地算力站」中切回 "+trial.slot+" 号站，再查看待处理记录。")]:[]),
    line(spacer(),button("暂不处理",()=>dialog.close()),go));
}
$("review").onclick=()=>run(async()=>{
  await eventCall("advance",{seconds:3});
  const current=await eventCall("status");
  if(current.comm!==selected.comm||current.allocation!==selected.allocation)throw Error(failures.STALE_ROUTE);
  if(current.trial){
    reviewTrial(current);
    return;
  }
  let out;
  try{out=await eventCall("dispatch-peek")}
  catch(e){
    if(e.message===failures.STALE_ROUTE)throw e;
    show("待处理任务",hint("当前没有可确认的回复。请检查分区授权和运行状态。任务可能仍在等待执行。"));
    return;
  }
  if(out.action!=="outbox"&&out.action!=="notice"){
    notify("文件尚未就绪，请稍后再试。");
    return;
  }
  if(out.action==="outbox"&&out.attachment?.name?.endsWith(".csv")&&out.file?.status==="queued"){
    const pending=await refresh();
    if(pending?.some(item=>item.kind==="csv"&&item.id===out.id)&&out.to===get(selected.comm)?.contacts?.[0]?.name){
      $("downloads").scrollIntoView({block:"nearest"});
      notify("请在待保存的算力成果中下载 CSV 后模拟确认。");
    }else{
      notify("没有找到这份 CSV 的下载入口。请核对原主控和文件通道，文件仍保留在待处理记录中。");
    }
    // Without a matching download, a generic receipt would mark this file
    // delivered even though the current contact could never retrieve it.
    return;
  }
  show("待确认回执",hint((out.request||"通知")+" · "+out.to),...out.parts.map(t=>node("p","",t)),
    ...(out.attachment?[hint("附件 · "+out.attachment.name)]:[]),
    line(spacer(),button("暂不确认",()=>dialog.close()),button("模拟确认",()=>update(async()=>{
      const next=await eventCall("dispatch-peek");
      if(next.index!==out.index||next.id!==out.id||next.request!==out.request||next.to!==out.to)throw Error("回执已改变，请重新查看。");
      await confirmSynthetic(out,deliveryHeader(out.to));
    }),"primary")));
});
$("groupRun").onclick=groupSelfCheck;
$("run").onclick=()=>run(()=>exercise("自检"));
$("zip").onclick=()=>run(()=>exercise("ZIP打包"));
$("join").onclick=()=>run(()=>exercise("表格查询"));
$("workspaceOutput").onclick=()=>run(exerciseOutput);
$("create").onclick=()=>create("work");
$("close").onclick=()=>dialog.close();
$("storage").onclick=()=>run(async()=>storageView(await request("/api/host/clean")));
$("runtime").onclick=()=>run(runtime);
$("reload").onclick=()=>run(refresh);
for(const b of $("filters").children)b.onclick=()=>{kind=b.dataset.kind;render()};
run(refresh);
badgeTimer=setTimeout(watchBadges,5000);

// Calibration uses a detached source canvas. Only the preview receives
// markers. Saving, local recognition and observation are separate actions.
const chatMarks=[
  ["title","聊天标题"],["msg_tl","消息区左上角"],["msg_br","消息区右下角"],
  ["input","输入框"],["search","搜索框"]
];
const samplePoints=[[285,35],[220,70],[778,489],[550,543],[110,38]];

function chatSample(title,next){
  const image=node("canvas");
  image.width=800;
  image.height=600;
  const g=image.getContext("2d");
  function box(x,y,w,h,color){
    g.fillStyle=color;
    g.fillRect(x,y,w,h);
  }
  function text(value,x,y,max,color="#34455e",size=17){
    g.fillStyle=color;
    g.font=size+"px sans-serif";
    g.fillText(value,x,y,max);
  }
  box(0,0,800,600,"#fff");
  box(0,0,220,600,"#eff2f7");
  box(14,19,192,36,"#fff");
  text("搜索",91,43,75,"#667690",16);
  box(0,70,220,70,"#d7e8ff");
  text(title,27,111,160);
  text(title,260,41,130,"#19283a",20);
  text("合成会话",680,41,90,"#667690",16);
  box(220,70,558,419,"#e8e8e8");
  text("在此输入消息",490,550,200,"#65748a");
  const header=[{x0:260,y0:25,x1:390,y1:45,text:title,score:.99}], lines=[], evidence=[];
  for(const [index,value] of (next?["已有气泡","/列表"]:["已有气泡"]).entries()){
    const top=100+index*65;
    box(272,top,179,41,"#fff");
    text(value,284,top+26,148);
    lines.push({x0:284,y0:top+10,x1:433,y1:top+31,text:value,score:.99});
    evidence.push({index,copied:value});
  }
  return {image,ocr:{header,lines,evidence},sample:true};
}

async function calibrationImage(file){
  if(file.size<45||file.size>2*1024*1024)throw Error("请选择不超过 2 MiB 的静态 PNG。");
  const bytes=new Uint8Array(await file.arrayBuffer()), view=new DataView(bytes.buffer);
  if(view.getUint32(0)!==0x89504e47||view.getUint32(4)!==0x0d0a1a0a||
     view.getUint32(8)!==13||view.getUint32(12)!==0x49484452)throw Error("文件头不符合 PNG 格式。");
  const w=view.getUint32(16), h=view.getUint32(20);
  if(!w||!h||w>8192||h>8192||w*h>8000000)throw Error("图片每边最多 8192 像素，总计最多 800 万像素。");
  for(let i=8;i<bytes.length;){
    if(i+12>bytes.length||i+12+view.getUint32(i)>bytes.length)throw Error("PNG 数据不完整。");
    if(view.getUint32(i+4)===0x6163544c)throw Error("请选择单帧 PNG，不能使用动画。");
    i+=12+view.getUint32(i);
  }
  const image=node("canvas");
  const bitmap=await createImageBitmap(new Blob([bytes],{type:"image/png"}))
    .catch(()=>{throw Error("无法解码这张 PNG。")});
  try{
    if(bitmap.width!==w||bitmap.height!==h)throw Error("图片方向或尺寸不一致，请重新导出。");
    image.width=w;
    image.height=h;
    image.getContext("2d").drawImage(bitmap,0,0);
  }finally{bitmap.close()}
  return {image,sample:false};
}

async function calibrationText(file){
  if(!file.size||file.size>65536)throw Error("文字 JSON 须为非空文件，最大 64 KiB。");
  let data;
  try{data=JSON.parse(new TextDecoder("utf-8",{fatal:true}).decode(await file.arrayBuffer()))}
  catch{throw Error("无法读取 UTF-8 JSON。")}
  const keys=(obj,names)=>obj&&typeof obj==="object"&&!Array.isArray(obj)&&
    Object.keys(obj).every(k=>names.includes(k));
  const validText=value=>typeof value==="string"&&value.length<=4096;
  const lines=rows=>Array.isArray(rows)&&rows.length<=512&&rows.every(l=>
    keys(l,["x0","y0","x1","y1","text","score"])&&validText(l.text)&&
    [l.x0,l.y0,l.x1,l.y1].every(Number.isInteger)&&l.x0>=0&&l.y0>=0&&l.x1>l.x0&&l.y1>l.y0&&
    Number.isFinite(l.score)&&l.score>=0&&l.score<=1);
  const used=new Set();
  if(!keys(data,["header","lines","group","evidence"])||!lines(data.header)||!data.header.length||
     !lines(data.lines)||("group" in data&&typeof data.group!=="boolean")||
     ("evidence" in data&&(!Array.isArray(data.evidence)||data.evidence.length>512)))
    throw Error("请核对 header 和 lines。可选字段仅限 group 和 evidence。");
  for(const e of data.evidence||[]){
    if(!keys(e,["index","copied","notified"])||!Number.isInteger(e.index)||e.index<0||used.has(e.index)||
       ("copied" in e&&!validText(e.copied))||("notified" in e&&!validText(e.notified)))
      throw Error("文字证据仅接受不重复的气泡编号和 copied、notified 文本。");
    used.add(e.index);
  }
  return data;
}

async function calibrateChat(rec){
  // Keep the allocation that opened this dialog, even after a page refresh.
  const allocation=selected.allocation;
  const currentRoute=()=>rec&&allocation&&rec.id===selected.comm&&allocation===selected.allocation;
  const call=(op,fields={})=>{
    if(!currentRoute())throw Error("通讯区已变更，请关闭窗口并刷新面板。");
    return request("/lab/event",{op,...fields},rec.id,allocation);
  };
  let saved=await call("calibration");
  const sample=next=>chatSample(rec.contacts?.[0]?.name||"主控",next);
  let frame=sample(false), tracks=[], active=0, timer, cursor, zoom=false;
  const canvas=node("canvas"), stage=node("div","cal-stage",canvas);
  const info=node("div","cal-state"), caption=small(""), location=small("");
  const message=node("p","cal-message"), outcome=node("div","cal-outcome");
  message.setAttribute("role","status");
  outcome.setAttribute("role","status");
  const rows=node("div","cal-steps");
  const mode=field("取点方式","select","click",[["click","单击 · 模拟停稳"],["hover","悬停 2 秒"]]);
  const x=field("X","number",""), y=field("Y","number","");
  const action=(label,work,cls="")=>button(label,()=>run(work),cls);
  const setPoint=button("确定坐标",()=>pick([x.el.valueAsNumber,y.el.valueAsNumber]));
  const apply=action("保存校准",save,"primary");
  const submit=action("提交观察",observe,"primary");
  const recognize=action("本机识别",readImage);
  const group=field("按群聊识别","checkbox","");
  group.box.className="line";
  const machine=line(group.box,recognize);
  const transcript=node("div","cal-transcript");
  transcript.setAttribute("role","status");
  group.el.onchange=()=>{
    if(frame.scan){
      frame.ocr=frame.scan=null;
      review();
    }
  };
  const restore=button("用已存点",()=>reset(true)), clear=button("重新取点",()=>reset(false));
  const undo=button("撤销",()=>{
    if(busy||!tracks.length)return;
    tracks.pop();
    select(tracks.length);
  });
  const check=field("已核对合成图和文字内容","checkbox","");
  check.box.className="line";
  check.el.onchange=updateSubmit;
  const textStatus=node("div","cal-text");
  const evidence=node("pre","cal-json");
  const preview=node("details","",node("summary","","核对文字及坐标"),evidence);
  const coord=node("div","cal-xy",x.box,y.box,setPoint);
  const side=node("div","cal-side",mode.box,rows,coord,line(undo,clear,restore),message,apply);
  const size=button("原尺寸",()=>{
    zoom=!zoom;
    stage.classList.toggle("actual",zoom);
    size.textContent=zoom?"适应窗口":"原尺寸";
    draw();
  });
  const pic=node("div","cal-pic",stage,line(caption,spacer(),location,size));
  const controls=node("div","cal-toolbar",fileButton("选择 PNG","image/png,.png",async file=>{
    if(!frame.sample){frame.ocr=frame.scan=null;review()}
    load(await calibrationImage(file));
  }),fileButton("导入文字 JSON","application/json,.json",async file=>{
    if(frame.sample)throw Error("请先选择与文字对应的合成 PNG。");
    frame.ocr=frame.scan=null;
    review();
    frame.ocr=await calibrationText(file);
    select(active);
    review();
  }),machine,spacer(),button("示例首屏",()=>load(sample(false))),button("示例下一屏",()=>load(sample(true))));
  const root=node("div","calibration",line(info,spacer(),action("读取布局",async()=>{
    const current=await call("calibration");
    if(!root.isConnected)return;
    saved=current;
    reset(true);
  })),hint(saved.ocr?"仅用合成图。选图在本页预览，保存只提交坐标。点击本机识别才把图发给本机模型，提交观察会处理模拟消息。":
      "仅用合成图。选图只在本页预览，保存只提交坐标。提交观察会把图像和文字送到本机通讯区，可能产生模拟消息。"),
    controls,node("div","cal-grid",pic,side),
    node("div","cal-evidence",transcript,line(textStatus,spacer(),check.box,submit),preview,outcome));
  show("微信窗口校准 · "+rec.id,root);
  function fileButton(label,accept,work){
    const input=node("input");
    Object.assign(input,{type:"file",accept,hidden:true});
    input.setAttribute("aria-label",label);
    input.onchange=()=>{
      const file=input.files[0];
      input.value="";
      if(file)run(async()=>{
        stop();
        try{await work(file)}
        catch(e){if(root.isConnected)feedback(e.message,true)}
      });
    };
    return node("span","",button(label,()=>{stop();input.click()}),input);
  }
  function load(next){
    if(!root.isConnected)return;
    const same=frame.image.width===next.image.width&&frame.image.height===next.image.height;
    frame=next;
    canvas.width=next.image.width;
    canvas.height=next.image.height;
    caption.textContent=(frame.sample?"合成示例":"本地 PNG")+" · "+canvas.width+" × "+canvas.height;
    location.textContent="";
    x.el.min=y.el.min=0;
    x.el.max=canvas.width-1;
    y.el.max=canvas.height-1;
    if(!same||!tracks.length)reset(true);
    else select(active);
    review();
  }
  function review(){
    check.el.checked=false;
    check.box.hidden=frame.sample||!frame.ocr;
    outcome.replaceChildren();
    preview.open=false;
    preview.hidden=!frame.ocr;
    evidence.textContent=frame.ocr?JSON.stringify(frame.ocr,null,2):"";
    transcript.replaceChildren();
    if(frame.scan&&frame.ocr){
      const {header,lines,group}=frame.ocr;
      const titles=header.filter(row=>row.x1>saved.points.msg_tl[0]-8).sort((a,b)=>a.x0-b.x0);
      transcript.append(node("strong","",(group?"群聊":"私聊")+" · "+titles.map(row=>row.text).join(" ")),
        node("p","",lines.map(row=>row.text).join("\n")||"未识别到消息文字。"),
        small("请对照图片核对标题和正文。识别文字不会充当复制或通知证据。"));
    }
    updateSubmit();
  }
  function matches(){
    return saved.calibrated&&saved.window.w===canvas.width&&saved.window.h===canvas.height;
  }
  function track(p){
    // One simulated move, then eight intervals of 250 ms at rest.
    return [[p[0]===0?1:0,p[1]],...Array(9).fill(p)];
  }
  function reset(useSaved){
    tracks=useSaved&&matches()?chatMarks.map(([key])=>track(saved.points[key])):[];
    select(tracks.length);
  }
  function feedback(text,error=false){
    message.textContent=text;
    message.classList.toggle("cal-bad",error);
  }
  function stop(){
    clearInterval(timer);
    timer=null;
    cursor=null;
  }
  const point=i=>tracks[i]?.at(-1);
  function issue(){
    if(tracks.length!==5)return "";
    const [title,tl,br,input,search]=tracks.map(t=>t.at(-1));
    if(tl[0]>=br[0]||tl[1]>=br[1])return "请核对消息区左上角和右下角。";
    if(title[1]>=tl[1]||title[0]<tl[0]-150)return "请把标题放在消息区上方的聊天窗口内。";
    if(input[1]<=br[1])return "输入框应在消息区下方。";
    if(search[0]>=tl[0])return "搜索框应在消息区左侧。";
    return "";
  }
  function select(i){
    stop();
    active=i;
    const same=matches();
    const name=saved.calibrated?"已存布局 "+saved.window.w+" × "+saved.window.h:"尚未校准 · 默认 1000 × 800";
    info.replaceChildren(node("span","pill"+(same?" running":""),name),
      small(saved.calibrated&&!same?"尺寸不符，请重新取点":"已取 "+tracks.length+" / 5 点"));
    if(saved.calibrated){
      const d=node("details","",node("summary","","已存坐标"),...chatMarks.map(([key,label])=>
        node("div","",label+" · "+saved.points[key].join(", "))));
      info.append(d);
    }
    rows.replaceChildren();
    for(const [j,[,label]] of chatMarks.entries()){
      const p=point(j);
      const b=button("",()=>select(j),j===i?"active":"");
      b.disabled=j>tracks.length;
      b.replaceChildren(node("span",p?"filled":"",String(j+1)),label,spacer(),small(p?p.join(", "):"—"));
      rows.append(b);
    }
    x.el.value=point(i)?.[0]??"";
    y.el.value=point(i)?.[1]??"";
    x.el.disabled=y.el.disabled=setPoint.disabled=i===5;
    undo.disabled=tracks.length===0;
    restore.disabled=!same;
    const bad=issue();
    apply.disabled=tracks.length!==5||!!bad;
    feedback(bad||(i<5?(mode.el.value==="click"?"单击图中的":"移到图中的")+chatMarks[i][1]+
      (mode.el.value==="click"?"，或填写坐标。":"，停稳 2 秒。"):"点击步骤可微调坐标。"),!!bad);
    updateSubmit();
    draw();
  }
  function pick(p,record){
    if(busy||active===5)return;
    if(!p.every(Number.isInteger)||p[0]<0||p[0]>=canvas.width||p[1]<0||p[1]>=canvas.height){
      feedback("坐标须为图片范围内的整数。",true);
      return;
    }
    tracks[active]=record||track(p);
    select(tracks.length);
  }
  function draw(){
    const g=canvas.getContext("2d");
    g.clearRect(0,0,canvas.width,canvas.height);
    g.drawImage(frame.image,0,0);
    const scale=canvas.width/(canvas.getBoundingClientRect().width||canvas.width);
    g.lineWidth=2*scale;
    if(point(2)){
      const [l,t]=point(1), [r,b]=point(2);
      g.fillStyle="#1557d60c";
      g.fillRect(l,t,r-l,b-t);
      g.strokeStyle="#1557d6";
      g.setLineDash([6*scale,4*scale]);
      g.strokeRect(l,t,r-l,b-t);
      g.setLineDash([]);
    }
    for(let i=0;i<5;i++){
      const p=point(i)||(frame.sample&&i===active?samplePoints[i]:null);
      if(!p)continue;
      g.save();
      g.translate(...p);
      g.scale(scale,scale);
      const color=point(i)?"#1557d6":"#a84304";
      g.lineWidth=2;
      g.fillStyle=point(i)?color:"#fff";
      g.strokeStyle=point(i)?"#fff":color;
      g.beginPath();
      g.arc(0,0,11,0,Math.PI*2);
      g.fill();
      g.stroke();
      g.fillStyle=point(i)?"#fff":color;
      g.font="bold 13px sans-serif";
      g.textAlign="center";
      g.textBaseline="middle";
      g.fillText(String(i+1),0,1);
      g.restore();
    }
  }
  function xy(e){
    const r=canvas.getBoundingClientRect();
    return [Math.floor((e.clientX-r.left)*canvas.width/r.width),Math.floor((e.clientY-r.top)*canvas.height/r.height)];
  }
  canvas.onclick=e=>{if(mode.el.value==="click")pick(xy(e))};
  canvas.onpointermove=e=>{
    cursor=xy(e);
    location.textContent=cursor.join(", ");
    if(mode.el.value!=="hover"||timer||active===5||busy)return;
    const record=[cursor];
    let movedAt=0;
    timer=setInterval(()=>{
      if(!dialog.open||!root.isConnected||document.hidden||busy)return stop();
      const tick=record.length;
      const last=record.at(-1);
      record.push(cursor);
      if(last[0]!==cursor[0]||last[1]!==cursor[1])movedAt=tick;
      if(movedAt&&tick-movedAt>=8)return pick(cursor,record);
      if(tick>=360){
        feedback("采样已超时。移动鼠标重新开始。",true);
        return stop();
      }
      feedback(movedAt?"保持静止 "+((8-tick+movedAt)/4).toFixed(2)+" 秒":"请移动鼠标到目标点，再停稳。");
    },250);
  };
  canvas.onpointerleave=()=>{
    location.textContent="";
    if(timer)select(active);
  };
  mode.el.onchange=()=>select(active);
  const layoutKey=()=>matches()&&chatMarks.every(([key],i)=>point(i)?.join()===saved.points[key].join())
    ?JSON.stringify(chatMarks.map(([key])=>saved.points[key])):"";
  function updateSubmit(){
    let reason="";
    const key=layoutKey();
    machine.hidden=!saved.ocr;
    const ready=selected.linked&&selected.mode==="auto"&&get(rec.id)?.wxbridge?.state==="running";
    recognize.disabled=frame.sample||!key||!ready;
    group.el.disabled=frame.sample;
    recognize.title=frame.sample?"先选择合成 PNG。":!key?"先保存与图片匹配的五点布局。":
      !ready?"请先启用会话通道和微信桥自动模式。":"只识别，不提交观察。";
    if(!key)reason="先保存与图片匹配的五点布局。";
    else if(frame.scan&&frame.scan!==key)reason="五点布局已更改，请再次识别。";
    else if(!ready)reason="请先启用会话通道和微信桥自动模式。";
    else if(!frame.ocr)reason=saved.ocr?"点击本机识别或导入文字 JSON。":"请为这张合成图导入文字 JSON。";
    else{
      const {header,lines}=frame.ocr;
      const [x,y]=point(0), [l,t]=point(1), [r,b]=point(2);
      const inside=(rows,x0,y0,x1,y1)=>rows.every(v=>v.x0>=x0&&v.x1<=x1&&v.y0>=y0&&v.y1<=y1);
      if(!inside(header,Math.max(x-260,0),Math.max(y-20,0),Math.min(x+260,canvas.width),Math.min(y+20,canvas.height)))
        reason="文字标题框超出标题区域，请调整标题点。";
      else if(!inside(lines,l,t,r,b))reason="文字框超出消息区，请调整第 2、3 点。";
    }
    submit.disabled=!!reason||!frame.sample&&!check.el.checked;
    if(reason)check.el.checked=false;
    textStatus.textContent=reason||"标题 "+frame.ocr.header.length+" 行 · 消息 "+frame.ocr.lines.length+" 行";
  }
  async function save(){
    stop();
    if(apply.disabled)return;
    const window={x:0,y:0,w:canvas.width,h:canvas.height};
    const result=await call("calibrate",{calibration:{window,tracks}});
    const current=await call("calibration");
    if(!root.isConnected)return;
    saved=current;
    reset(true);
    if(!matches()||chatMarks.some(([key])=>result.points[key].join()!==saved.points[key].join()))
      throw Error("布局已变更，请重新读取。");
    feedback("五点校准已保存并回读。");
  }
  function encodeImage(){
    const png=frame.image.toDataURL("image/png").split(",")[1];
    if(!png||png.length>Math.ceil(2*1024*1024/3)*4||atob(png).length>2*1024*1024)
      throw Error("去除元数据后图片超过 2 MiB，请用更简洁的合成图。");
    return png;
  }
  async function readImage(){
    stop();
    if(!saved.ocr||recognize.disabled)return;
    if(!currentRoute())throw Error("通讯区已变更，请关闭窗口并刷新面板。");
    const key=layoutKey(), source=frame, isGroup=group.el.checked;
    frame.ocr=frame.scan=null;
    review();
    recognize.disabled=group.el.disabled=true;
    recognize.textContent="正在识别…";
    try{
      const result=await request("/lab/recognize",{png:encodeImage(),group:isGroup},rec.id,allocation);
      if(!root.isConnected||frame!==source)return;
      if(layoutKey()!==key||group.el.checked!==isGroup)throw Error("布局或群聊选项已改变，请重新识别。");
      if(result.group!==isGroup||!Array.isArray(result.header)||!result.header.length||!Array.isArray(result.lines))
        throw Error("本机识别没有返回有效的文字框。");
      frame.ocr={header:result.header,lines:result.lines,group:isGroup};
      frame.scan=key;
      review();
      feedback("识别完成，请核对下方文字。");
      transcript.scrollIntoView({block:"nearest"});
    }catch(e){
      if(root.isConnected&&frame===source)feedback(e instanceof TypeError?"本机识别连接中断。":e.message,true);
    }finally{
      recognize.textContent="本机识别";
      updateSubmit();
    }
  }
  async function observe(){
    stop();
    if(submit.disabled)return;
    const png=encodeImage();
    const observed=await call("observe",{id:crypto.randomUUID(),panel:{png,...frame.ocr}});
    if(!root.isConnected)return;
    const alignment={first:"已建立首屏基线",overlap:"已对齐上次画面",same:"与上次相同",lost:"画面未对齐"};
    outcome.replaceChildren(node("strong","",(alignment[observed.alignment]||observed.alignment)+
      " · "+observed.bubbles+" 个气泡 · "+observed.items.length+" 条处理结果"));
    for(const item of observed.items){
      const labels={reply:"本地回复",drop:"已忽略",forward:"已转入模拟助手队列",buffer:"已暂存",retry:"待复核"};
      outcome.append(node("p","",(labels[item.action]||item.action)+" · "+(item.reason||item.text||item.id||"")));
    }
    await refresh();
    updateSubmit();
  }
  const observer=new ResizeObserver(draw);
  observer.observe(canvas);
  dialog.addEventListener("close",()=>{
    stop();
    observer.disconnect();
    root.remove();
    canvas.width=canvas.height=0;
  },{once:true});
  load(frame);
}
