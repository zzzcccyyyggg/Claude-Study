package main

import (
	"testing"
)

// Run the shipped JavaScript against the in-memory panel HTTP handler.
// Only the small DOM shim and the competing operator are synthetic.
const desktopPageSetup = `
  Object.defineProperties(Element.prototype,{
    valueAsNumber:{get(){return this.value===""?NaN:Number(this.value)}},
    firstElementChild:{get(){return this.children.find(e=>e instanceof Element)}},
    lastElementChild:{get(){return this.children.findLast(e=>e instanceof Element)}}
  });
  Element.prototype.prepend=function(item){this.children.unshift(item)};
  Element.prototype.remove=function(){
    const owner=all(content).find(e=>e.children.includes(this));
    if(owner)owner.children.splice(owner.children.indexOf(this),1);
  };
  const id="ws01", slot=2, base="/api/workspaces/"+id+"/stations/"+slot+"/";
  const openSettings=async()=>{
    stations(get(id));
    await click(find("2 号电脑设置"));
    assert.equal($("dlgtitle").textContent,"2 号站 · 电脑设置",content.textContent);
  };
  const inputs=()=>all(content).filter(x=>x.tagName==="INPUT");
  const named=k=>inputs().find(e=>e.name===k);
  const draft=()=>content.querySelector("form");
  const read=()=>request(base+"state");
  const writes=()=>trace.filter(x=>x.path===base+"settings"||x.path===base+"connection");
`

func TestPanelStationPagePause(t *testing.T) {
	runPanelPage(t, editFixture(t), desktopPageSetup+`
  const before=await read();
  assert.equal(before.activity,"unknown");
  assert.equal(before.edit.length,26);
  for(const k of ["edit","activity"])assert(!Object.hasOwn(JSON.parse(JSON.stringify(before)),k));
  await openSettings();
  const old=named("cpu_percent").value;
  named("cpu_percent").value=Number(old)===67?66:67;
  draft().oninput();
  assert(find("暂停接单").disabled&&find("暂时离线").disabled);
  await find("暂停接单").onclick();
  assert.equal(writes().length,0);
  await click(find("放弃修改并重新读取"));
  assert.equal(named("cpu_percent").value,old);
  await click(find("暂停接单"));
  assert.match(content.textContent,/暂时没有/);
  await click(find("返回设置"));
  assert.equal(writes().length,0);
  await click(find("暂停接单"));
  const next=find("确认暂停接单");
  const doit=next.onclick();
  await next.onclick();
  await doit;
  assert(!dialog.open);
  const pause=await read(), sent=writes();
  assert.equal(sent.length,1);
  assert.equal(sent[0].headers["X-Local-Station-Edit"],before.edit);
  assert.equal(sent[0].headers["X-Local-Station-Activity"],"unknown");
  assert.deepEqual(pause.settings,{...before.settings,paused:true});
  assert.notEqual(pause.edit,before.edit);
  await openSettings();
  await click(find("恢复接单"));
  assert.deepEqual((await read()).settings,before.settings);
  assert.equal(writes().length,2);
`)
}

func TestPanelStationPageLateRead(t *testing.T) {
	runPanelPage(t, editFixture(t), desktopPageSetup+`
  const stored=await read(), exchange=fetch;
  await assert.rejects(()=>request(base+"settings",{}),e=>e.code==="STALE_STATION");
  await assert.rejects(()=>request(base+"connection",{},undefined,undefined,undefined,{id,slot:1,edit:stored.edit}),
      e=>e.code==="STALE_STATION");
  for(const k of ["x-local-station-edit","x-local-station-activity"]){
    fetch=async(path,req)=>{
      const reply=await exchange(path,req), get=reply.headers.get;
      reply.headers.get=key=>key.toLowerCase()===k?null:get(key);
      return reply;
    };
    await assert.rejects(read,e=>e.code==="STALE_STATION");
  }
  assert.equal(writes().length,0);
  let release;
  const held=new Promise(r=>{release=r});
  fetch=async(path,req)=>{
    const result=await exchange(path,req);
    await held;
    return result;
  };
  stations(get(id));
  const late=find("2 号电脑设置").onclick();
  show("另一页",hint("已切换"));
  release();
  await late;
  assert.equal($("dlgtitle").textContent,"另一页");
  assert.equal(content.textContent,"已切换");
  assert.equal(writes().length,0);
  fetch=exchange;
  await openSettings();
  const changed=await request(base+"connection",{disconnected:true},undefined,undefined,undefined,stored);
  assert(changed.settings.disconnected);
  fetch=(path,req)=>exchange(path,path===base+"settings"?{...req,want:409}:req);
  await click(find("暂停接单"));
  await click(find("确认暂停接单"));
  assert.equal(writes().length,2);
  assert.equal(writes()[1].data.error.code,"STALE_STATION");
  assert(find("保存电脑设置").disabled&&find("暂停接单").disabled);
  assert.match(content.textContent,/重新读取/);
  await click(find("重新读取"));
  assert(find("请求重连"));
  assert.equal(writes().length,2,"reloading replayed a stale write");
`)
}

func TestPanelStationPageConfirmActivity(t *testing.T) {
	runPanelPage(t, editFixture(t), desktopPageSetup+`
  const exchange=fetch;
  // These counts can change between the display and confirmation clicks.
  // The real handler still sees "unknown" when the request comes back.
  fetch=async(path,req)=>{
    if(path===base+"settings")return exchange(path,{...req,want:409});
    const res=await exchange(path,req), get=res.headers.get;
    if(path===base+"state")res.headers.get=key=>key==="X-Local-Station-Activity"?"2,4,1":get(key);
    return res;
  };
  await openSettings();
  assert.match(content.textContent,/运行中 2 · 排队 4 · 取消中 1/);
  await click(find("暂停接单"));
  assert.match(content.textContent,/运行中 2 · 排队 4 · 取消中 1/);
  await click(find("确认暂停接单"));
  assert.equal(writes().length,1);
  assert.equal(writes()[0].headers["X-Local-Station-Activity"],"2,4,1");
  assert.equal(writes()[0].data.error.code,"STALE_ACTIVITY");
  assert.match(content.textContent,/任务数有变化/);
  assert(find("保存电脑设置").disabled);
  assert(!(await read()).settings.paused);
`)
}
