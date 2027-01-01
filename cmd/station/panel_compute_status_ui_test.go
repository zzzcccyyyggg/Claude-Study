package main

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"wscompute/proto"
)

// Use the embedded renderer and polling functions. Only the display and
// clock are stubbed. No browser, listener or original bundle is needed.
func runComputeStatusUI(t *testing.T, data any, checks string) {
	t.Helper()
	path, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is needed to exercise the embedded panel")
	}
	js, err := panelAssets.ReadFile("panel/panel.js")
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	b.WriteString(`"use strict";
const assert=require("node:assert/strict");
const display=tag=>({tag,children:[],dataset:{},isConnected:true,
  append(...children){this.children.push(...children)},
  replaceChildren(...children){this.children=children},
  querySelectorAll(){return []},querySelector(){return null}});
const document={createElement:display,querySelectorAll:()=>[],hidden:false};
const content=display("div"),dialog={open:true},$=()=>display("div");
const items=[], busy=false, show=()=>{};
let delay=0;
const setTimeout=(fn,ms)=>{delay=ms},clearTimeout=()=>{};
const walk=e=>typeof e==="object"&&e!==null?[e,...e.children.flatMap(walk)]:[];
const tags=(e,tag)=>walk(e).filter(v=>v.tag===tag);
const text=e=>typeof e==="object"&&e!==null?e.children.map(text).join(""):String(e);
const rows=e=>tags(e,"tr").map(r=>r.children.map(text));
const render=(view,box=display("div"))=>{
  const snapshot=JSON.stringify(view);
  renderStationReport(box,view);
  assert.equal(JSON.stringify(view),snapshot,"changed the observed response");
  assert(!walk(box).some(n=>["button","input","a","form","select","textarea"].includes(n.tag)||n.onclick));
  return box;
};
`)
	for _, part := range [][2]string{
		{"const node =", "function icon("},
		{"function stationAge(", "async function desktopPreferences("},
		{"let badgeTimer,watching=", `document.addEventListener("visibilitychange"`},
	} {
		start := bytes.Index(js, []byte(part[0]))
		end := bytes.Index(js, []byte(part[1]))
		if start < 0 || end <= start {
			t.Fatalf("missing panel section %q", part)
		}
		b.Write(js[start:end])
	}
	b.WriteString("\nconst data=")
	if err := json.NewEncoder(&b).Encode(data); err != nil {
		t.Fatal(err)
	}
	b.WriteString(";\n")
	b.WriteString(checks)
	cmd := exec.CommandContext(t.Context(), path, "-")
	cmd.Stdin = &b
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compute status: %v\n%s", err, out)
	}
}

func TestPanelComputeReportRefresh(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	a, b := strings.Repeat("a", 26), strings.Repeat("b", 26)
	online := func(jobs ...proto.ActiveJob) *proto.PcStatus {
		return &proto.PcStatus{Online: true, Version: "0.38.0", RTTms: 14,
			Workload: &proto.Workload{MaxJobs: 3, CPUPercent: 40, MemoryMB: 1536, Running: append([]proto.ActiveJob{}, jobs...)}}
	}
	// The selected route need not be station one. Auxiliary telemetry
	// must not become part of the primary workload.
	z := f.p.z
	z.captureStation("ws01", 2, online(proto.ActiveJob{ID: strings.Repeat("c", 26), Task: "其他站", State: "running"}))
	get := func(s *proto.PcStatus) row {
		z.captureStation("ws01", 1, s)
		return f.call("GET", "/ws01/compute", "", 200)
	}
	active := get(online(proto.ActiveJob{ID: a, Task: "自检", State: "running"}, proto.ActiveJob{ID: b, Task: "ZIP打包", State: "cancelling"}))
	empty := get(online())
	lost := get(&proto.PcStatus{})
	if active["workload"] == nil || empty["workload"] == nil || lost["workload"] != nil || lost["online"] != false {
		t.Fatalf("unexpected workload snapshots %v, %v, %v", active["workload"], empty["workload"], lost["workload"])
	}
	runComputeStatusUI(t, row{"active": active, "empty": empty, "lost": lost, "a": a, "b": b}, `
const reads=[];
let view=data.active;
async function request(path,...args){
  assert.deepEqual(args,[]);
  reads.push(path);
  if(path==="/api/workspaces")return [];
  assert.equal(path,"/api/workspaces/ws01/compute");
  return view;
}
(async()=>{
  await stationReport({id:"ws01"});
  const box=stationDetails.box;
  const jobs=tags(box,"li");
  assert.equal(jobs.length,2);
  assert.match(text(box),/运行中任务（2）/);
  assert.match(text(box),/同时 3 个任务.*CPU 40%.*内存 1536 MiB/);
  assert.match(text(jobs[0]),/自检.*运行中/);
  assert.match(text(jobs[1]),/ZIP打包.*正在取消/);
  assert.deepEqual(tags(box,"code").map(text),[data.a,data.b]);
  assert(!text(box).includes("其他站"));
  assert(text(box).includes("14 ms"));
  view=data.empty;
  await watchBadges();
  assert.equal(delay,5000);
  assert.match(text(box),/运行中任务（0）.*当前没有运行中的任务。/);
  assert(!text(box).includes(data.a)&&!text(box).includes(data.b));
  view=data.lost;
  await watchBadges();
  assert.equal(delay,5000);
  assert(!/资源上限|当前没有运行中的任务|运行中任务|其他站|14 ms/.test(text(box)));
  assert.deepEqual(reads,["/api/workspaces/ws01/compute","/api/workspaces","/api/workspaces/ws01/compute",
    "/api/workspaces","/api/workspaces/ws01/compute"]);
  dialog.open=false;
  await watchBadges();
  assert.equal(reads.length,6);
})().catch(e=>{console.error(e);process.exitCode=1});
`)
}

func TestPanelComputeReportTiers(t *testing.T) {
	// The three sets are different on purpose. Neither a neighboring slot
	// nor the current workspace selection supplies station one's values.
	runComputeStatusUI(t, nil, `
const first={slot:1,label:"主站",paired:true,online:true,effective:["native","task","task","unknown"]};
const second={slot:2,label:"副站",paired:true,online:true,effective:[]};
const third={slot:3,label:"三号",paired:true,online:true,paused:true,effective:["task"]};
const all={maxStations:2,stations:[first,second,third],online:true,server:["task","script","native"],set:["task","native"],
           station:["task","native"],effective:["task","native"]};
const badges=e=>tags(e,"span").map(text);
const view=render(all);
assert(text(view).includes("最多 2 台"));
assert.deepEqual(badges(view),["在线，生效 ①③","在线，生效 无","暂停"]);
assert.deepEqual(rows(view),[
  ["档","服务器上限","这一套","电脑主人","生效"],
  ["① 固定任务","允许","开","同意","✓"],
  ["② 受控程序","允许","关","没同意","—"],
  ["③ 原生运行","允许","开","同意","✓"]
]);
assert.equal(tags(view,"caption")[0].children[0],"一号站档位");
for(const row of tags(view,"tr").slice(1)){
  assert.deepEqual(tags(row,"td").map(e=>e.dataset.label),rows(view)[0].slice(1));
}
const slots=[{...second,effective:["script"]},{...first,effective:[]},{...third,expired:true,paused:false}];
render({...all,stations:slots,server:["task","script"],set:[],station:["script"],effective:[]},view);
assert.deepEqual(badges(view),["在线，生效 ②","在线，生效 无","已到期"]);
assert(text(view).includes("在线，但这一套一档都没开"));
assert.deepEqual(rows(view).slice(1),[
  ["① 固定任务","允许","关","没同意","—"],
  ["② 受控程序","允许","关","同意","—"],
  ["③ 原生运行","没开","—","没同意","—"]
]);
const paused={...all,paused:true,set:[],stations:[{...first,paused:true},second]};
render(paused,view);
assert(!text(view).includes("一档都没开"));
assert.deepEqual(badges(view),["暂停","在线，生效 无"]);
assert(!text(view).includes("✓"));
const offline={...all,online:false,stations:[{...first,online:false},{...second,effective:["script"]}]};
render(offline,view);
assert.deepEqual(badges(view),["离线","在线，生效 ②"]);
assert.deepEqual(rows(view).slice(1).map(r=>r.slice(3)),[["—","—"],["—","—"],["—","—"]]);
assert(!text(view).includes("同意"));
render({...all,stations:[{...first,expired:true},second]},view);
assert.deepEqual(badges(view),["已到期","在线，生效 无"]);
assert(text(view).includes("同意")&&!text(view).includes("✓"));
render({stations:[null,{slot:4},{slot:3,waiting:true},{slot:1,online:true}]},view);
assert.deepEqual(badges(view),["待确认"]);
render({stations:[{slot:1},{slot:2,paired:true,online:true},{slot:3,paired:true,online:false,paused:true}]},view);
assert.deepEqual(badges(view),["空位","在线","离线"]);
for(const maxStations of [0,1.1,4,"3",null,true,undefined]){
  render({...all,maxStations},view);
  assert(!text(view).includes("最多 "));
}
for(const maxStations of [1,2,3]){
  render({...all,maxStations},view);
  assert(text(view).includes("最多 "+maxStations+" 台"));
  assert.equal(badges(view).length,3);
}
render({enabled:true},view);
assert.equal(tags(view,"table").length,0);
assert.equal(badges(view).length,0);
assert(!text(view).includes("一档都没开"));
`)
}

func TestPanelComputeReportWorkload(t *testing.T) {
	runComputeStatusUI(t, nil, `
const id="a".repeat(26);
const job={id,task:"ZIP解包",state:"running",message:"private-marker",result:"private-marker"};
const work={maxJobs:1,cpuPercent:10,memoryMB:512,running:[job]};
const primary={slot:1,online:true,paired:true,effective:["task"]};
const v={online:true,stations:[primary],workload:work};
const box=render(v);
assert.deepEqual(tags(box,"code").map(text),[id]);
assert(!text(box).includes("private-marker"));
const malformed=[null,[],{...job,state:"queued"},{...job,state:"done"},{...job,id:"0".repeat(26)},
  {...job,id:"a".repeat(25)},{...job,id:[]},{...job,task:"<invalid>"},{...job,task:"a".repeat(25)},{...job,task:null}];
render({...v,workload:{...work,running:[...malformed,job]}},box);
assert.deepEqual(tags(box,"code").map(text),[id]);
assert.equal(tags(box,"li").length,1);
assert(!text(box).includes("invalid"));
for(const bad of [{maxJobs:0},{maxJobs:17},{maxJobs:"1"},{cpuPercent:9},{cpuPercent:101},
  {memoryMB:511},{memoryMB:1048577},{memoryMB:512.5},{running:null},{running:{}},{running:Array(25).fill(job)}]){
  render({...v,workload:{...work,...bad}},box);
  assert(!text(box).includes("运行中任务"));
  assert(!text(box).includes("资源上限"));
}
const jobs=Array.from({length:24},(_,i)=>({...job,id:String.fromCharCode(97+i).repeat(26),
  task:"A".repeat(24),state:i%2?"cancelling":"running"}));
render({...v,workload:{maxJobs:16,cpuPercent:100,memoryMB:1048576,running:jobs}},box);
assert.equal(tags(box,"li").length,24);
assert.deepEqual(tags(box,"code").map(text),jobs.map(j=>j.id));
assert(text(box).includes("运行中任务（24）"));
for(const invalid of [{online:false},{workload:null},{workload:undefined}]){
  render({...v,...invalid},box);
  assert.equal(tags(box,"li").length,0);
  assert(!text(box).includes("运行中任务"));
}
render({...v,rttMs:17,stations:[{...primary,expired:true}]},box);
assert(text(box).includes("已到期")&&text(box).includes("17 ms")&&text(box).includes(id));
assert(!text(box).includes("生效 ①"));
render({...v,paused:true,stations:[{...primary,paused:true}],workload:{...work,running:[{...job,state:"cancelling"}]}},box);
assert(text(box).includes("正在取消"));
const seen={kind:"put",bytes:131072,ms:250,at:"2026-01-01T00:00:00Z"};
render({...v,online:false,lastXfer:seen,updateVersion:"0.44.1",stations:[{...primary,online:false,lastOnline:seen.at}]},box);
assert(text(box).includes("最近上传")&&text(box).includes("512.0 KB/秒")&&text(box).includes("上次在线"));
assert(!text(box).includes("0.44.1")&&!text(box).includes("正在取消"));
`)
}
