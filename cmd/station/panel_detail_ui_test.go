package main

import (
	"bytes"
	"os/exec"
	"testing"
)

// A delayed observation belongs to one open dialog and one list snapshot.
// It must never turn a saved failure into a new control on a different card.
func TestPanelDetailDisplayRefresh(t *testing.T) {
	path, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is needed to execute the embedded panel JavaScript")
	}
	src, err := panelAssets.ReadFile("panel/panel.js")
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(src, []byte("async function readWorkspaceDetail("))
	j := bytes.Index(src, []byte("function details(rec)"))
	if i < 0 || j <= i {
		t.Fatal("missing workspace detail renderer")
	}
	var script bytes.Buffer
	script.WriteString(`"use strict";
const assert=require("node:assert/strict");
const states={running:"运行中",stopped:"已停止",failed:"失败",destroyed:"已拆除"};
let item,pending=[],observations=[],dialog={open:true};
const get=id=>item?.id===id?item:null;
const node=(tag,cls,text)=>text,small=text=>text;
const request=path=>new Promise((resolve,reject)=>pending.push({path,resolve,reject}));
function drawMemory(box,view){box.sample=view?.memoryNow||null}
function drawBridgeDetail(box,view){box.dataset.display=view.state;observations.push(view.id)}
function prepare(role,state){
  item=Object.freeze({id:"ws02",role,state});
  const status={},bridge=role==="comm"?{dataset:{display:"previous"},replaceChildren(...v){this.v=v}}:null;
  const memory=role==="work"?{sample:1}:null;
  const q={"[data-workspace-state]":status,"[data-memory-for]":memory,"[data-bridge-detail]":bridge};
  return {dataset:{workspaceFor:item.id,workspaceRole:role},isConnected:true,querySelector:k=>q[k],status,bridge,memory};
}
function requestFor(box){
  const done=readWorkspaceDetail(box);
  const call=pending.shift();
  assert.equal(call.path,"/api/workspaces/ws02");
  const rec=item;
  const respond=async changes=>{
    call.resolve({...rec,record:{...rec},...changes});
    await done;
  };
  return {respond,fail:async()=>{call.reject(Error("unavailable"));await done}};
}
`)
	script.Write(src[i:j])
	script.WriteString(`
(async()=>{
  const stale=prepare("work","failed");
  await requestFor(stale).respond({state:"running",failedStep:"旧失败"});
  assert.match(stale.status.textContent,/运行中.*保存.*失败/);
  assert.ok(!stale.status.textContent.includes("旧失败"));
  assert.equal(item.state,"failed");
  await requestFor(stale).respond({state:"failed",failedStep:"对账"});
  assert.equal(stale.status.textContent,"失败 · 对账");
  const work=prepare("work","running");
  const prior=requestFor(work),last=requestFor(work);
  await last.respond({memoryNow:2});
  await prior.respond({state:"stopped",memoryNow:1});
  assert.equal(work.memory.sample,2);
  assert.equal(work.status.textContent,"运行中");
  await requestFor(work).fail();
  assert.equal(work.memory.sample,null);
  assert.match(work.status.textContent,/重试/);
  await requestFor(work).respond({id:"ws01",memoryNow:5});
  assert.equal(work.memory.sample,null);
  assert.match(work.status.textContent,/刷新/);
  await requestFor(work).respond({record:null,memoryNow:5});
  assert.equal(work.memory.sample,null);
  const comm=prepare("comm","running");
  await requestFor(comm).respond({state:"running"});
  assert.equal(comm.bridge.dataset.display,"running");
  await requestFor(comm).respond({state:"stopped"});
  assert.equal(comm.bridge.dataset.display,undefined);
  assert.match(comm.bridge.v[1],/状态与记录不一致/);
  await requestFor(comm).respond({record:{...item,state:"stopped"}});
  assert.match(comm.status.textContent,/刷新/);
  await requestFor(comm).respond({role:"work"});
  await requestFor(comm).respond({record:{...item,id:"ws01"}});
  await requestFor(comm).respond({state:"unknown"});
  assert.deepEqual(observations,["ws02"]);
  const oldText=comm.status.textContent;
  const obsolete=requestFor(comm);
  item={...item};
  await obsolete.respond({});
  const closed=requestFor(comm);
  dialog.open=false;
  await closed.respond({});
  dialog.open=true;
  const replaced=requestFor(comm);
  comm.isConnected=false;
  await replaced.respond({});
  assert.deepEqual(observations,["ws02"]);
  assert.equal(comm.status.textContent,oldText);
  assert.deepEqual(pending,[]);
})().catch(e=>{console.error(e);process.exitCode=1});
`)
	cmd := exec.CommandContext(t.Context(), path, "-")
	cmd.Stdin = &script
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("workspace detail display: %v\n%s", e, out)
	}
}
