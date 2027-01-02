package main

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"testing"
)

const panelCommDOM = `
const all=el=>el instanceof Element?[el,...el.children.flatMap(all)]:[];
class Element{
  constructor(tag){
    this.tagName=tag.toUpperCase();this.className="";this.children=[];this.dataset={};
    this.disabled=this.hidden=false;this.value="";this.attributes={};
  }
  append(...children){this.children.push(...children)}
  add(o){this.append(o)}
  replaceChildren(...nodes){this.children=nodes}
  setAttribute(k,v){this.attributes[k]=String(v)}
  removeAttribute(k){delete this.attributes[k]}
  get options(){return this.children}
  get textContent(){return this.children.map(c=>c instanceof Element?c.textContent:String(c)).join("")}
  set textContent(t){this.children=[t]}
  get isConnected(){return all(content).includes(this)}
  querySelectorAll(s){return all(this).filter(e=>s[0]==="."?e.className===s.slice(1):e.tagName===s.toUpperCase())}
  querySelector(s){return this.querySelectorAll(s)[0]}
  showModal(){this.open=true}
  close(){this.open=false}
  focus(){}
  scrollIntoView(){}
}
class Option extends Element{constructor(label,id){super("option");this.value=id;this.textContent=label}}
const ids={},document={hidden:false,addEventListener(){},createElementNS:(_,tag)=>new Element(tag),createElement:tag=>new Element(tag),getElementById:id=>ids[id]??=new Element(id)};
const setTimeout=()=>{},clearTimeout=()=>{};
`

// Only the shipped panel functions run here. The list, host and status come
// from the in-memory HTTP handler. No fetch can escape this synthetic page.
func panelCommSnapshot(t *testing.T, p *localPanel) row {
	t.Helper()
	var list []row
	var host, status row
	panelJSON(t, p, panelFixtureRequest(t, "GET", panelCollectionPath, ""), 200, "", &list)
	panelJSON(t, p, panelFixtureRequest(t, "GET", "/api/host", ""), 200, "", &host)
	reply := panelRecord(t, p, panelFixtureRequest(t, "POST", panelEventPath, `{"op":"status"}`), 200)
	if err := json.Unmarshal(reply.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	status["allocation"] = reply.Header().Get("X-Local-Allocation")
	return row{"host": host, "list": list, "status": status}
}

func runPanelComm(t *testing.T, data row, checks string) []json.RawMessage {
	t.Helper()
	path, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is needed to execute the embedded panel")
	}
	js, err := panelAssets.ReadFile("panel/panel.js")
	if err != nil {
		t.Fatal(err)
	}
	var script bytes.Buffer
	script.WriteString(`"use strict";
const assert=require("node:assert/strict");
const snapshots=`)
	if err := json.NewEncoder(&script).Encode(data); err != nil {
		t.Fatal(err)
	}
	script.WriteString(`;
` + panelCommDOM + `
let snapshot,live,reads=0,stationDetails=null;
const posts=[],downloadPeers=[];
const request=async(path,q)=>{
  if(path==="/lab/download"){downloadPeers.push(q.peer);return {items:[]}}
  if(q){assert.equal(path,"/api/workspaces");posts.push(q);return {id:"ws03",state:"running"}}
  if(path==="/api/host")return snapshot.host;
  assert.equal(path,"/api/workspaces");reads++;return live;
};
const eventCall=async op=>{assert.equal(op,"status");return snapshot.status};
const change=async(rec,action,q)=>{assert.equal(action,"contacts");posts.push(q)};
const show=(title,el)=>{content.replaceChildren(el);dialog.showModal()};
const run=fn=>fn(),notify=()=>{};
function form(title,send,...fields){
  const f=node("form","",...fields,node("button","primary",title));
  f.send=send;return f;
}
const regionControls=()=>({box:line(),read:()=>({})});
const noop=()=>{},readBridgeStatus=noop,drawBadge=noop;
const icon=()=>node("span",""),memoryBox=icon;
const inventory=w=>w?.stationInventory??w?.compute;
`)
	for _, bounds := range [][2]string{
		{"const $ =", "function icon("},
		{"function field(", "function form("},
		{"const resourceFields =", "function remove(rec)"},
		{"function contacts(rec){", "function resources(rec){"},
		{"function labBridgeReady(", "function bridgePill("},
		{"function metric(", "function drawBadge("},
		{"let badgeTimer,", `document.addEventListener("visibilitychange"`},
		{"function render(){", "const bridgeStates ="},
		{"async function refresh(){", "async function confirmSynthetic("},
		{"function clearDownloads(", "async function exerciseOutput("},
	} {
		// The form editor also has local helpers such as render(). Only
		// top-level declarations can delimit the source used by this test.
		i, j := bytes.Index(js, []byte("\n"+bounds[0])), bytes.Index(js, []byte("\n"+bounds[1]))
		if i < 0 || j <= i {
			t.Fatalf("missing panel functions %q", bounds)
		}
		script.Write(js[i:j])
	}
	script.WriteString(`
(async()=>{
  const load=async s=>{dialog.close();snapshot=s;live=s.list;await refresh()};
  const editor=()=>content.querySelector("form");
  const fieldByName=label=>all(content).find(el=>el.tagName==="LABEL"&&el.children[0]===label)?.children[1];
  const open=()=>{create("comm");fieldByName("显示名").value="通讯测试"};
  const target=()=>fieldByName("连接到工作区");
  const buttonDisabled=()=>editor().querySelector(".primary").disabled;
  const choose=(el,id)=>{el.value=id;el.onchange()};
  const poll=async rows=>{live=rows;await watchBadges()};
`)
	script.WriteString(checks)
	script.WriteString(`
  process.stdout.write(JSON.stringify(posts));
})().catch(err=>{console.error(err);process.exitCode=1});
`)
	cmd := exec.CommandContext(t.Context(), path, "-")
	cmd.Stdin = &script
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var requests []json.RawMessage
	if err := json.Unmarshal(out, &requests); err != nil {
		t.Fatalf("%v: %.500s", err, out)
	}
	return requests
}

func TestPanelCommTargetChoice(t *testing.T) {
	p := emptyPanelFixture(t)
	samples := row{"empty": panelCommSnapshot(t, p)}
	for i, body := range []string{`{"name":"甲区"}`, `{"name":"乙区"}`} {
		panelJSON(t, p, panelFixtureRequest(t, "POST", panelCollectionPath, body), 202, "", nil)
		samples[[]string{"one", "two"}[i]] = panelCommSnapshot(t, p)
	}
	posts := runPanelComm(t, samples, `
  const [a,b]=snapshots.two.list;
  await load(snapshots.empty);open();
  assert.equal(target().value,"");assert(target().disabled&&buttonDisabled());
  await assert.rejects(editor().send(),/先创建工作区/);
  await load(snapshots.one);open();
  assert.equal(target().value,"ws01");assert(!buttonDisabled());
  await load(snapshots.two);open();
  assert.deepEqual(target().options.map(o=>o.value),["","ws01","ws02"]);
  assert.equal(target().value,"");assert(buttonDisabled());
  const before=reads;
  await assert.rejects(editor().send(),/请选择/);
  assert.equal(reads,before);assert.equal(posts.length,0);
  choose(target(),"ws02");assert(!buttonDisabled());
  fieldByName("内存 (MiB)").value="2051";
  await poll([b,a]);assert.equal(target().value,"ws02");
  await poll([a,{...b,state:"destroying"},{...a,id:"ws03",state:"destroyed"},{...b,id:"ws04",role:"comm"}]);
  assert.equal(target().value,"");assert(buttonDisabled());
  assert.deepEqual(target().options.map(o=>o.value),["","ws01"]);
  assert.equal(fieldByName("内存 (MiB)").value,"2051");
  assert.equal(fieldByName("显示名").value,"通讯测试");
  await assert.rejects(editor().send(),/ws02.*重新选择/);
  await poll([a,b]);assert.equal(target().value,"");assert(buttonDisabled());
  await assert.rejects(editor().send(),/ws02.*重新选择/);
  choose(target(),"ws02");
  await poll([a]);assert.equal(target().value,"");
  choose(fieldByName("类型"),"work");assert(!buttonDisabled());
  choose(fieldByName("类型"),"comm");assert.equal(target().value,"");
  await poll([a,b]);
  assert.equal(posts.length,0);
  choose(target(),"ws02");await editor().send();
  assert.equal(posts.length,1);
  assert.deepEqual(posts[0],{name:"通讯测试",role:"comm",target:"ws02",contact:"主控",orcalink:true,cpus:1,memoryMB:3072});
`)
	if len(posts) != 1 {
		t.Fatalf("expected exactly one creation, got %d", len(posts))
	}
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelCollectionPath, string(posts[0])), 202, "", nil)
	m := p.z.manager
	r, ok := m.Get("ws03")
	if !ok || r.Target != "ws02" || r.Link == nil || !r.Link.Enabled || !r.Link.Paired || r.Xfer == nil || r.Xfer.Enabled || r.Xfer.Keyed {
		t.Fatal("the new communication area must pair with the chosen work area only, without any file grant")
	}
	if m.Authorize(r.ID, "ws02") != nil || m.Authorize(r.ID, "ws01") == nil || m.AuthorizeFiles(r.ID, "ws02") == nil {
		t.Fatal("wrong message or file route after creation")
	}
}
