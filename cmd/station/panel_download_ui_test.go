package main

import (
	"bytes"
	"os/exec"
	"testing"
)

// Exercise the embedded UI against private synthetic event replies. The
// durable byte sources and exact HTTP checks are covered by the Go fixtures.
func TestPanelDownloadUI(t *testing.T) {
	path, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is needed to execute the embedded panel JavaScript")
	}
	js, err := panelAssets.ReadFile("panel/panel.js")
	if err != nil {
		t.Fatal(err)
	}
	var script bytes.Buffer
	script.WriteString(`"use strict";
const assert=require("node:assert/strict");
const crypto=require("node:crypto");
const {TextEncoder,TextDecoder}=require("node:util");
const atob=x=>Buffer.from(x,"base64").toString("latin1");
const btoa=x=>Buffer.from(x,"latin1").toString("base64");
const nodes={};
const node=(tag,cls,...children)=>({tag,cls,children,setAttribute(){},
  replaceChildren(...items){this.children=items},append(...items){this.children.push(...items)}});
const $=id=>nodes[id]??=node("box","");
const small=s=>node("small","",s),hint=s=>node("p","",s),spacer=()=>node("span","");
const line=(...kids)=>node("div","",...kids);
const button=(text,click)=>({text,click});
const run=fn=>fn();
const failures={STALE_ROUTE:"route changed"};
const notify=()=>{};
const saved=[],revoked=[];
class Blob{constructor(parts){this.bytes=Buffer.from(parts[0])}}
const URL={createObjectURL:b=>b,revokeObjectURL:b=>revoked.push(b)};
const setTimeout=fn=>fn();
const document={createElement:tag=>({click(){assert.equal(tag,"a");saved.push([this.download,this.href.bytes])}})};
const peer="主控", comm={name:"通信",contacts:[{name:peer}]};
const get=id=>id==="ws02"?comm:{name:"工作区"};
let selected={comm:"ws02",work:"ws01",allocation:"2",mode:"auto",files:true,linked:true};
let rows=[],trace=[],counter=0,revoke=false;
async function request(path,q,zone,allocation){
  assert.equal(path,"/lab/download");assert.equal(q.peer,peer);
  assert.equal(zone,"ws02");assert.equal(allocation,"2");
  if(revoke)throw Error("revoked");
  if(!q.id)return {items:rows.map(({id,name,kind,size})=>({id,name,kind,size}))};
  return rows.find(r=>r.id===q.id);
}
async function refresh(){
 clearDownloads();selected={...selected};await showDownloads(selected,get(selected.comm));
}
let active;
async function eventCall(op,p={}){
 switch(op){
 case "advance":return {items:[{id:"m",action:"forward",work:"ws01",agent:"codex"}]};
 case "message":
  if(p.message.attachment)return {action:"buffer",inbound:p.message.attachment};
  if(p.message.text.startsWith("/取 ")){
    assert.equal(p.message.text,"/取 "+active.name);
    rows.push(active);return {receipt:active.id,attachment:active.attachment};
  }
  return {};
 case "dispatch-peek":
  if(!active)return {action:"notice",kind:"ack",id:"ack",to:peer,request:"m",parts:["开始"]};
  const result={action:"outbox",id:"offer",to:peer,request:"m",parts:["任务完成"],
    file:{name:active.name,size:active.size,status:active.kind==="zip"?"offered":"queued"}};
  if(active.kind==="csv"){rows.push(active);Object.assign(result,active)}
  return result;
 case "assistant":return {next:p.assistant.use_result?"completed":"wait",choice:{},steps:[],handle:"x",can_compute:true};
 case "compute":{
   const zip=p.task==="ZIP打包",kind=zip?"zip":"csv",id=kind+(++counter),name=id+"."+kind;
   const bytes=Buffer.from(zip?"packed-"+counter:"区域,合计\n东区,15\n西区,2\n");
   active={id,name,kind,size:bytes.length,to:peer,parts:zip?[]:["表格完成"],index:0,attachment:{name,data:bytes.toString("base64")}};
   return {action:"completed",slot:2,requests:["run","get"]};
 }
 case "runtime-status":return {stations:[]};
 case "drain":{
   trace.push([p.id,p.index]);
   const i=rows.findIndex(r=>r.id===p.id);
   const done=i<0||p.index===rows[i].parts.length;
   if(i>=0&&done)rows.splice(i,1);
   return {status:"sent",done};
 }
 default:throw Error(op);
 }
}
`)
	for _, pair := range [][2]string{
		{"async function confirmSynthetic(", "function inspectDispatch("},
		{"function clearDownloads(", "async function exerciseOutput("},
		{"function joinedSales(", `$("review").onclick`},
	} {
		start, end := bytes.Index(js, []byte(pair[0])), bytes.Index(js, []byte(pair[1]))
		if start < 0 || end <= start {
			t.Fatalf("missing UI functions %q", pair)
		}
		script.Write(js[start:end])
	}
	script.WriteString(`
(async()=>{
 const box=$("downloads");
 const buttons=i=>box.children[2+i].children.slice(-2);
 await showDownloads({},{});
 assert.equal(box.children.length,0);
 for(const task of ["ZIP打包","ZIP打包","表格查询"]){
   active=null;await exercise(task);
 }
 assert.deepEqual(trace.map(x=>x[0]),["ack","offer","ack","offer","ack"]);
 assert.equal(rows.length,3);
 assert.equal(box.hidden,false);
 assert.match(box.children[1].children[0],/下载.*模拟确认/);
 const stale=buttons(0)[0];
 await refresh();
 await assert.rejects(stale.click(),/route changed/);
 for(const i of [0,2,0]){
   const [download]=buttons(i);
   await download.click();
   assert.deepEqual(saved.at(-1),[rows[i].name,Buffer.from(rows[i].attachment.data,"base64")]);
   assert.equal(revoked.length,saved.length);
 }
 assert.equal(trace.length,5);
 assert.equal(rows.length,3);
 revoke=true;
 await assert.rejects(buttons(1)[0].click(),/revoked/);
 assert.equal(box.hidden,true);
 assert.equal(saved.length,3);
 revoke=false;await refresh();
 for(const i of [1,1,0])await buttons(i)[1].click();
 assert.deepEqual(trace.slice(5),[["zip2",0],["csv3",0],["csv3",1],["zip1",0]]);
 assert.equal(rows.length,0);
 assert.equal(box.hidden,true);
})().catch(e=>{console.error(e);process.exitCode=1});
`)
	cmd := exec.CommandContext(t.Context(), path, "-")
	cmd.Stdin = &script
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("panel downloads: %v\n%s", e, out)
	}
}

func TestPanelPrivateFileSteps(t *testing.T) {
	for _, button := range []string{"zip", "join"} {
		t.Run(button, func(t *testing.T) {
			f := newPanelComputeFixture(t, false)
			runPanelPage(t, f.p, `
     const name="`+button+`";
     await click($(name));
     const result=$("events").textContent, box=$("downloads");
     // ZIP was claimed via /取. Its pending download is a separate
     // receipt. Only a queued CSV must still hold a pending turn.
     assert(!box.hidden,result+" "+box.textContent);
     if(name==="join")assert(selected.pending>0);
     const [submit]=calls("compute"), [wait]=calls("wait");
     assert.equal(submit.data.job,wait.data.job);
     assert.equal(submit.headers["X-Local-Station"],"1");
     const chain=[...submit.data.requests,"jobs",...wait.data.requests];
     assert.equal(chain.filter(op=>op==="run").length,1);
     assert.equal(chain.filter(op=>op==="put").length,2);
     assert(chain.includes("wait")&&chain.includes("get")&&result.includes(chain.join(" → ")),result);
     assert.match(box.textContent,name==="zip"?/下载示例 ZIP/:/下载汇总 CSV/);
     const confirm=box.querySelectorAll("button").find(b=>b.textContent==="模拟确认");
     await click(confirm);
     assert(box.hidden&&!selected.notices&&!selected.pending&&!$("groupRun").disabled);
     assert.equal(calls("compute").length,1);
   `)
		})
	}
}

// Swapping the first two contacts keeps the original private chat in
// the roster, but removes its CSV from the panel's download list.
func TestPanelPendingCSVPrimaryChange(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	runPanelPage(t, f.p, `
  const roster=get(selected.comm), owner=roster.contacts[0];
  const other={name:"另一位",agent:"claude"}, box=$("downloads");
  const setOrder=async contacts=>{
    await change(roster,"contacts",{contacts,groups:roster.groups});
    await refresh();
    assert.equal(get(selected.comm).contacts[0].name,contacts[0].name);
  };
  const listed=()=>trace.filter(r=>r.path==="/lab/download"&&!r.body.id).at(-1).data.items;
  const confirm=()=>box.querySelectorAll("button").filter(b=>b.textContent==="模拟确认");
  await setOrder([owner,other]);
  await click($("join"));
  const [saved]=listed();
  assert.equal(listed().length,1);
  assert.equal(saved.kind,"csv");
  assert.equal(selected.pending,1);
  assert(!box.hidden);
  const before=calls("drain").length;
  await setOrder([other,owner]);
  assert(box.hidden&&!$("review").hidden);
  assert.deepEqual(listed(),[]);
  await click($("review"));
  const head=calls("dispatch-peek").at(-1).data;
  assert.equal(head.id,saved.id);
  assert.equal(head.to,owner.name);
  assert.equal(head.file.status,"queued");
  // Exercise any available generic confirmation, not just its label.
  const wrong=dialog.open&&find("模拟确认");
  if(wrong&&!wrong.disabled&&!wrong.hidden)await click(wrong);
  assert.equal(calls("drain").length,before,"generic review consumed an unavailable CSV");
  assert.equal(selected.pending,1);
  assert(box.hidden&&!$("review").hidden);
  if(dialog.open)dialog.close();
  await setOrder([owner,other]);
  assert.deepEqual(listed(),[saved]);
  assert(!box.hidden&&!$("review").hidden);
  assert.equal(confirm().length,1);
  await click(confirm()[0]);
  const completed=calls("drain").slice(before);
  assert(completed.length&&completed.every(r=>r.body.id===saved.id&&r.body.delivery[0].title===owner.name));
  assert(completed.at(-1).data.done);
  assert.equal(calls("compute").length,1);
  assert.equal(selected.pending,0);
  assert.deepEqual(listed(),[]);
  assert(box.hidden&&$("review").hidden);
 `)
}

// The text has already gone out. A transient failure to read the download
// list must leave just the file pending, even for the original contact.
func TestPanelPendingCSVListUnavailable(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	runPanelPage(t, f.p, `
  await click($("join"));
  const queued=calls("dispatch-peek").at(-1).data;
  assert.equal(queued.file.status,"queued");
  assert(queued.parts.length>0);
  for(const [index,text] of queued.parts.entries()){
    await eventCall("advance",{seconds:5});
    const before=[{side:"L",text:"前文"}];
    const delivery=[{title:queued.to,before,checks:[{after:[...before,{side:"R",text}]}]}];
    const sent=await eventCall("drain",{id:queued.id,index,delivery});
    assert.equal(sent.status,"sent");
    assert.equal(sent.done,false);
  }
  const count=calls("drain").length, transport=fetch;
  let interrupted=0;
  fetch=async(path,req)=>{
    if(path==="/lab/download"&&!JSON.parse(req.body).id){
      interrupted++;
      throw new TypeError("synthetic list interruption");
    }
    return transport(path,req);
  };
  try{await click($("review"))}finally{fetch=transport}
  assert.equal(interrupted,1);
  const wrong=dialog.open&&find("模拟确认");
  if(wrong&&!wrong.disabled&&!wrong.hidden)await click(wrong);
  assert.equal(calls("drain").length,count);
  assert.equal(selected.pending,1);
  if(dialog.open)dialog.close();
  await click($("review"));
  const box=$("downloads");
  assert(!box.hidden);
  await click(box.querySelectorAll("button").find(b=>b.textContent==="模拟确认"));
  const sent=calls("drain").slice(count).filter(r=>r.data.status==="sent");
  assert.equal(sent.length,1);
  assert.equal(sent[0].body.id,queued.id);
  assert.equal(sent[0].body.index,queued.parts.length);
  assert(sent[0].data.done&&box.hidden&&!selected.pending);
 `)
}
