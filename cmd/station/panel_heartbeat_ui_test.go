package main

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"testing"
)

// Run the actual embedded panel functions with a minimal in-memory display.
// No browser, panel server, network or installed packages are required.
func TestPanelHeartbeatUI(t *testing.T) {
	js, err := panelAssets.ReadFile("panel/panel.js")
	if err != nil {
		t.Fatal(err)
	}
	var script bytes.Buffer
	script.WriteString(`"use strict";
const assert=require("node:assert/strict");
const node=(tag,cls,...children)=>({tag,cls,children});
const button=text=>node("button","",text);
const hint=text=>node("p","hint",text);
const small=text=>node("small","",text);
const display=()=>({dataset:{},children:[],
  replaceChildren(...nodes){this.children=nodes},
  append(...nodes){this.children.push(...nodes)}});
let selected={};
`)
	for _, pair := range [][2]string{
		{"const bridgeReasons=", "function details("},
		{"function stationBadge(", "const inventory="},
		{"function drawBadge(", "let badgeTimer"},
	} {
		start := bytes.Index(js, []byte(pair[0]))
		end := bytes.Index(js, []byte(pair[1]))
		if start < 0 || end <= start {
			t.Fatalf("missing panel functions %q", pair)
		}
		script.Write(js[start:end])
	}
	// Exercise the HTTP projection. A list miss and an absent file are
	// different states even though the same lab route is ready in both.
	f := newPanelComputeFixture(t, false)
	var load func()
	f.p.enqueueBridge = func(fn func()) { load = fn }
	first := f.list()
	if load == nil {
		t.Fatal("list did not queue a heartbeat read")
	}
	load()
	detail := f.call("GET", "/ws02", "", 200)
	status := func() row {
		var result row
		panelJSON(t, f.p, panelFixtureRequest(t, "POST", panelEventPath, `{"op":"status"}`), 200, "", &result)
		return result
	}
	active := status()
	f.call("POST", "/ws02/wxbridge-mode", `{"mode":"manual"}`, 200)
	panelJSON(t, f.p, panelFixtureRequest(t, "POST", panelEventPath, `{"op":"mode-poll"}`), 200, "", nil)
	script.WriteString("const http=")
	if err := json.NewEncoder(&script).Encode(row{"first": first, "detail": detail, "auto": active, "manual": status()}); err != nil {
		t.Fatal(err)
	}
	script.WriteString(`
assert.equal(bridgeIndicator(http.first.ws02),null);
assert.equal(bridgeIndicator(http.detail).tone,"bad");
assert(labBridgeReady(http.auto,http.first.ws02,http.first.ws01));
assert(labBridgeReady(http.auto,http.detail,http.first.ws01));
assert(!labBridgeReady(http.manual,http.detail,http.first.ws01));
const work={id:"ws01",role:"work",state:"running"};
const base={id:"ws02",target:"ws01",role:"comm",state:"running",components:{desktop:true,wxbridge:true}};
const comm=(state,fields={})=>({...base,wxbridge:{state,...fields}});
for(const rec of [base,{...comm("running"),role:"work"},{...comm("running"),state:"stopped"},null]){
  assert.equal(bridgeIndicator(rec),null);
  assert.equal(bridgeMode(rec),null);
}
const badge=display();
for(const [state,fields,tone,label] of [
  ["absent",{age:200},"bad","没在跑"],["unknown",{age:200},"idle","无法读取"],
  ["diag",{age:200},"idle","让出"],["off",{age:200},"idle","关闭"],
  ["running",{age:91,contactsBad:true},"bad","没在跑"],
  ["running",{age:90},"ok","运行中"],["starting",{},"idle","启动中"],
  ["paused",{contactsBad:true},"warn","名单"],["running",{contactsBad:true},"warn","名单"],
  ["paused",{age:null},"warn","人工"],["not-ready",{why:"no-peers"},"warn","名单为空"],
  ["not-ready",{why:"bad-targets"},"bad","未连接"],
  ["no-window",{},"bad","窗口"],["logged-out",{},"bad","扫码"],
  ["needs-calibration",{},"warn","校准"],["wrong-chat",{},"warn","主控"]
]){
  drawBadge(badge,comm(state,fields));
  const pill=badge.children[1];
  assert.equal(pill.cls,"pill bridge-"+tone);
  assert(pill.children[0].includes(label));
  assert(pill.title);
}
drawBadge(badge,base);
assert.deepEqual(badge.children,[]);
drawBadge(badge,{...work,compute:{paired:true,online:true}});
assert.equal(badge.children[1].children[0],"算力站 在线");
const title=(state,fields)=>bridgeIndicator(comm(state,fields)).title;
assert.match(title("running",{age:119}),/1 分钟/);
assert.match(title("running",{age:120}),/2 分钟/);
assert.match(title("running",{contacts:3,groups:2}),/3 个微信号、2 个群/);
assert.match(title("logged-out",{why:"bad-worktree"}),/工作树/);
assert(!title("logged-out",{why:"secret-marker"}).includes("secret-marker"));
assert(bridgeMode(comm("paused")).manual);
assert(!bridgeMode(comm("paused",{manual:false})).manual);
assert(bridgeMode(comm("no-window",{manual:true})).manual);
assert(!bridgeMode(comm("off")).switchable);
assert(!bridgeMode({...comm("running"),components:{wxbridge:false}}).switchable);
for(const data of [comm("absent"),comm("unknown"),comm("running",{age:91})]){
  assert(bridgeMode(data).switchable);
  assert.match(bridgeMode(data).hint,/保留/);
}
assert.match(bridgeMode(comm("running",{age:90})).hint,/10 秒/);
const route={comm:"ws02",work:"ws01",linked:true,mode:"auto"};
for(const rec of [base,comm("absent"),comm("running",{age:91})])assert(labBridgeReady(route,rec,work));
for(const changes of [{state:"stopped"},{components:{wxbridge:false}},{components:{desktop:false}},
  {targetValid:false},{target:"ws03"},{id:"ws04"}])assert(!labBridgeReady(route,{...comm("running"),...changes},work));
assert(!labBridgeReady({...route,linked:false},base,work));
assert(!labBridgeReady({...route,mode:"manual"},base,work));
assert(!labBridgeReady(route,base,{...work,state:"stopped"}));
const detail=display();
const toggle=()=>detail.children.find(n=>n.tag==="button")?.children[0];
drawBridgeDetail(detail,comm("paused"));
assert.equal(toggle(),"切至自动");
drawBridgeDetail(detail,{...comm("paused"),modeRequest:"auto"});
assert.equal(toggle(),"切至人工");
selected={...route,mode:"manual"};
drawBridgeDetail(detail,comm("absent"));
assert.equal(toggle(),"切至自动");
drawBridgeDetail(detail,comm("off"));
assert.equal(toggle(),undefined);
drawBridgeDetail(detail,{...comm("running"),state:"stopped"});
assert.equal(toggle(),undefined);
`)
	path, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is needed to execute the embedded panel JavaScript")
	}
	cmd := exec.Command(path, "-")
	cmd.Stdin = &script
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("panel heartbeat display: %v\n%s", err, out)
	}
}
