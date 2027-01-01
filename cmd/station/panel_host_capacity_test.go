package main

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"testing"

	"wscompute/workspace"
)

// A configured limit of 99 is a display value, not an increase in local
// slots. The work reservation and available memory differ deliberately.
func capacityPanel(t *testing.T) *localPanel {
	t.Helper()
	m := workspace.NewWithLimits(workspace.Limits{CPUs: 4, MemoryMB: 16384, AvailableMB: 3072})
	_, err := m.LoadInstalledProfile([]byte("COMM=private,group\nCOMPUTE=task\nCOMPUTE_STATIONS=2\nMAX_RUNNING=99\nMAX_SHARED=1\nHOST_RESERVE_MB=4096\n"))
	if err != nil {
		t.Fatal(err)
	}
	p := &localPanel{host: panelFixtureHost, z: newZoneHost(m)}
	t.Cleanup(p.z.close)
	t.Cleanup(p.stopComputeCache)
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelCollectionPath,
		`{"name":"示例工作区","cpus":1,"memoryMB":8192}`), 202, "", nil)
	return p
}

func panelHostSnapshot(t *testing.T, p *localPanel) json.RawMessage {
	t.Helper()
	var s json.RawMessage
	panelJSON(t, p, panelFixtureRequest(t, "GET", "/api/host", ""), 200, "", &s)
	return s
}

func TestPanelHostCapacityAdmission(t *testing.T) {
	p := capacityPanel(t)
	check := func(work, shared, maxRunning, available int) {
		t.Helper()
		var res struct{ Capacity workspace.InventoryCapacity }
		if err := json.Unmarshal(panelHostSnapshot(t, p), &res); err != nil {
			t.Fatal(err)
		}
		c := res.Capacity
		if c.Running != work || c.SharedRunning != shared {
			t.Fatalf("work=%d shared=%d", c.Running, c.SharedRunning)
		}
		for _, check := range []struct {
			name string
			n    *int
			want int
		}{{"limit", c.MaxRunning, maxRunning}, {"cores", c.CPUCores, 4},
			{"available", c.MemAvailableMB, available}, {"allocatable", c.MemAllocatableMB, 12288},
			{"committed", c.MemCommittedMB, 8192}} {
			if check.n == nil || *check.n != check.want {
				t.Errorf("expected %s=%d in %s", check.name, check.want, panelHostSnapshot(t, p))
			}
		}
	}
	check(1, 0, 99, 3072)
	const comm = `{"role":"comm","target":"ws01","name":"示例通讯区","orcalink":false,"cpus":1,"memoryMB":3072}`
	if err := p.z.manager.UpdateCapacity(0, 1, 3071); err != nil {
		t.Fatal(err)
	}
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelCollectionPath, comm), 409, "PRECONDITION", nil)
	check(1, 0, 0, 3071)
	if err := p.z.manager.UpdateCapacity(0, 1, 3072); err != nil {
		t.Fatal(err)
	}
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelCollectionPath, comm), 202, "", nil)
	check(1, 1, 0, 3072)
	if err := p.z.manager.UpdateCapacity(0, 0, 0); err != nil {
		t.Fatal(err)
	}
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelCollectionPath,
		`{"name":"等待名额","cpus":1,"memoryMB":1024}`), 202, "", nil)
	if r, ok := p.z.manager.Get("ws03"); !ok || r.State != "stopped" {
		t.Fatal("a zero running limit must keep a new work area stopped")
	}
	check(1, 1, 0, 0)
}

func TestPanelHostCapacityUI(t *testing.T) {
	path, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is needed to execute the embedded panel JavaScript")
	}
	js, err := panelAssets.ReadFile("panel/panel.js")
	if err != nil {
		t.Fatal(err)
	}
	p := capacityPanel(t)
	mixed := newPanelComputeFixture(t, false).p
	zero := emptyPanelFixture(t)
	if err := zero.z.manager.UpdateCapacity(0, 0, 0); err != nil {
		t.Fatal(err)
	}
	fixtures, err := json.Marshal(map[string]json.RawMessage{
		"custom": panelHostSnapshot(t, p), "mixed": panelHostSnapshot(t, mixed), "zero": panelHostSnapshot(t, zero),
	})
	if err != nil {
		t.Fatal(err)
	}
	var script bytes.Buffer
	script.WriteString(`"use strict";
const assert=require("node:assert/strict");
const snapshots=`)
	script.Write(fixtures)
	script.WriteString(`;
let host,items=[],selected={},kind,editor,fields={},sent=[],gets=[];
const roles={work:"工作区",comm:"通讯区"},states={running:"运行中"};
const node=(tag,className,...children)=>({
  tag,className,children,dataset:{},
  append(...nodes){this.children.push(...nodes)},
  replaceChildren(...nodes){this.children=nodes},
  setAttribute(k,v){this[k]=v},
  set textContent(v){this.children=[v]},
  get textContent(){return this.children.map(e=>e.textContent??e).join("")}
});
const nodes={},$=id=>nodes[id]??=node("div",""),get=id=>items.find(x=>x.id===id);
const button=(text,onclick)=>Object.assign(node("button","",text),{onclick});
const small=text=>node("small","",text),hint=text=>node("p","hint",text);
const line=()=>node("div","line"),icon=line,spacer=line,memoryBox=line;
const field=(label,type,value,options=[])=>{
  const el=fields[label]={value:String(value),options,focus(){},setAttribute(k,v){this[k]=v}};
  return {el,box:node("label","",label)};
};
const regionControls=()=>({box:line(),read:()=>({})});
const form=(label,send,...children)=>Object.assign(node("form","",...children),{send});
const show=(title,f)=>{editor=f};
const request=(path,q)=>{
  if(q){sent.push({path,q});return {id:"ws02",state:"running"}}
  gets.push(path);
  if(path==="/api/host")return host;
  assert.equal(path,"/api/workspaces");
  return [{id:"ws01",name:"示例工作区",role:"work",state:"running"}];
};
const change=(rec,action,q)=>request("/api/workspaces/"+rec.id+"/"+action,q);
const eventCall=op=>{assert.equal(op,"status");return {}};
const dialog={open:false},noop=()=>{},clearDownloads=noop,render=noop,readBridgeStatus=noop,
  inventory=noop,labBridgeReady=noop,outputRestriction=noop,showDownloads=noop,drawBadge=noop;
`)
	for _, bounds := range [][2]string{
		{"const resourceFields =", "function remove(rec)"},
		{"function resources(rec){", "function stationAge("},
		{"function metric(", "function drawBadge("},
		{"async function refresh(){", "async function confirmSynthetic("},
	} {
		i, j := bytes.Index(js, []byte(bounds[0])), bytes.Index(js, []byte(bounds[1]))
		if i < 0 || j <= i {
			t.Fatalf("missing embedded panel functions %q", bounds)
		}
		script.Write(js[i:j])
	}
	script.WriteString(`
(async()=>{
  const summary=$("summary");
  const flatten=n=>n?.children?[n,...n.children.flatMap(flatten)]:[];
  const byClass=(n,name)=>flatten(n).filter(e=>e.className.split(" ").includes(name));
  const findBtn=text=>flatten(editor).find(e=>e.tag==="button"&&e.textContent===text);
  const notice=()=>byClass(editor,"resource-notice")[0];
  const cpu=()=>fields["CPU 核数"],mem=()=>fields["内存 (MiB)"];
  const input=(el,v)=>{el.value=String(v);el.oninput()};
  const switchRole=role=>{fields.类型.value=role;fields.类型.onchange()};
  const open=role=>{fields={};create(role);fields.显示名.value=role==="comm"?"本地通讯区":"待启动工作区";fields.自动配对会话通道.checked=false};
  const load=async data=>{
    host=data;gets=[];await refresh();
    assert.deepEqual(gets,["/api/host","/api/workspaces"]);
    assert.doesNotMatch(summary.textContent,/NaN|undefined|null|Infinity/);
  };
  const c=snapshots.custom.capacity;
  await load(snapshots.mixed);
  assert.match(summary.textContent,/另有通讯区 1 \/ 1/);
  assert.match(summary.textContent,/可分配 15\.3 GB/);
  assert.match(summary.textContent,/工作区剩余内存12\.3 GB工作区已占 3\.0 GB/);
  open("comm");
  await assert.rejects(editor.send(),/通讯区同时运行上限/);
  await load(snapshots.zero);
  assert.match(summary.textContent,/0 \/ 0 套/);
  assert.match(summary.textContent,/可用内存0 MB/);
  assert.equal(byClass(summary,"capacity-slots").length,0);
  open("work");
  assert.match(notice().textContent,/同时运行上限.*仍可创建/);
  switchRole("comm");
  await assert.rejects(editor.send(),/通讯区同时运行上限/);
  for(const missing of [undefined,null,{...c,cpuCores:0},{...c,cpuCores:2.5},
      {...c,memAllocatableMB:null},{...c,memCommittedMB:-1},{...c,memCommittedMB:NaN}]){
    await load({capacity:missing});
    assert.doesNotMatch(summary.textContent,/可分配/);
    assert.match(summary.textContent,/工作区剩余内存未知/);
    open("work");assert.equal(cpu(),undefined);await editor.send();
    assert.deepEqual(sent.pop().q,{role:"work",name:"待启动工作区"});
    resources({id:"ws02",state:"stopped",role:"work",cpus:2,memoryMB:2048});
    assert.throws(()=>editor.send(),/无法读取主机资源/);
  }
  await load({capacity:{...c,maxRunning:null,sharedRunning:1,maxShared:2,memAvailableMB:null}});
  assert.match(summary.textContent,/无法读取可用内存未知可分配 12\.0 GB/);
  assert.doesNotMatch(summary.textContent,/另有通讯区/);
  open("comm");assert.equal(notice().hidden,true);
  await load({capacity:{...c,memAvailableMB:0}});
  open("comm");await assert.rejects(editor.send(),/可用 0 MiB/);
  resources({id:"ws02",role:"comm",state:"stopped",cpus:1,memoryMB:6144});
  assert.equal(notice().hidden,true);
  assert.equal(findBtn("用满整机").hidden,true);
  await load({capacity:{...c,memCommittedMB:13000,memAvailableMB:3071}});
  assert.match(summary.textContent,/工作区剩余内存0 MB/);
  open("comm");await assert.rejects(editor.send(),/需要 3072 MiB.*3071 MiB/);
  input(mem(),3071);assert.equal(notice().hidden,true);
  await load({capacity:{...c,memAllocatableMB:0,memCommittedMB:0}});
  open("work");assert.equal(mem().max,0);
  await assert.rejects(editor.send(),/低于最低要求/);
  await load({capacity:{...c,cpuCores:1,memAllocatableMB:1153,memCommittedMB:0}});
  open("work");assert.deepEqual([cpu().value,mem().value],["1","1153"]);
  switchRole("comm");assert.equal(mem().value,"1153");
  await load({capacity:{...c,defaultCpus:3,defaultMemoryMB:3333,minMemoryMB:1536}});
  open("work");assert.deepEqual([cpu().value,mem().value,mem().min],["3","3333",1536]);
  switchRole("comm");assert.deepEqual([cpu().value,mem().value],["1","3072"]);
  switchRole("work");assert.equal(mem().value,"3333");
  await load({capacity:{...c,defaultCpus:null,defaultMemoryMB:null,minMemoryMB:null}});
  open("work");assert.deepEqual([cpu().value,mem().value,mem().min],["2","3072",1024]);
  await load({capacity:{...c,cpuCores:2048,memAllocatableMB:2**25}});
  open("work");findBtn("用满整机").onclick();
  assert.deepEqual([cpu().value,mem().value],["1024","16777216"]);
  await load(snapshots.custom);
  assert.match(summary.textContent,/1 \/ 99 套可用内存3\.0 GB可分配 12\.0 GB工作区剩余内存4\.0 GB工作区已占 8\.0 GB/);
  const slots=byClass(summary,"capacity-slots")[0];
  assert.equal(slots.children.length,8);assert.equal(byClass(slots,"on").length,1);
  const record={id:"ws02",name:"待启动工作区",linkedFrom:[],role:"work",state:"stopped",cpus:2,memoryMB:4097};
  for(const state of ["stopped","failed"])assert.match(card({...record,state}).textContent,/启动需要 4097 MiB.*4096 MiB/);
  assert.doesNotMatch(card({...record,state:"running"}).textContent,/启动需要/);
  open("work");
  assert.deepEqual([cpu().max,mem().min,mem().max],[4,1024,12288]);
  findBtn("用满整机").onclick();
  assert.deepEqual([cpu().value,mem().value],["4","12288"]);
  assert.match(notice().textContent,/4096 MiB.*仍可创建/);
  switchRole("comm");
  assert.equal(findBtn("用满整机").hidden,true);
  assert.deepEqual([cpu().value,mem().value],["1","3072"]);
  // The shared reset button uses host defaults even in the comm form.
  findBtn("默认").onclick();
  assert.deepEqual([cpu().value,mem().value],["2","3072"]);
  switchRole("work");assert.deepEqual([cpu().value,mem().value],["2","3072"]);
  for(const n of [0,5,1.5,""]){input(cpu(),n);await assert.rejects(editor.send(),/核数/)}
  findBtn("默认").onclick();
  for(const n of [1023,12289,4096.5,""]){input(mem(),n);await assert.rejects(editor.send(),/内存/)}
  input(mem(),4096);assert.equal(notice().hidden,true);
  input(mem(),4097);assert.match(notice().textContent,/建好后先不启动/);
  assert.equal(sent.length,0);
  await editor.send();
  resources(record);
  assert.equal(mem().value,"4097");
  assert.match(notice().textContent,/启动前/);
  assert.throws(()=>editor.send(),/请先修改/);
  input(mem(),1153);editor.send();
  open("comm");await editor.send();
  assert.equal(sent.length,3);
  process.stdout.write(JSON.stringify(sent));
})().catch(err=>{console.error(err);process.exitCode=1});
`)
	cmd := exec.CommandContext(t.Context(), path, "-")
	cmd.Stdin = &script
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var actions []struct {
		Path string
		Q    json.RawMessage
	}
	if err := json.Unmarshal(out, &actions); err != nil || len(actions) != 3 {
		t.Fatalf("%v: %.500s", err, out)
	}
	for i, test := range []struct {
		path      string
		want      int
		id, state string
		cores, mb int
	}{
		{panelCollectionPath, 202, "ws02", "stopped", 2, 4097},
		{panelCollectionPath + "/ws02/resources", 200, "ws02", "stopped", 2, 1153},
		{panelCollectionPath, 202, "ws03", "running", 1, 3072},
	} {
		a := actions[i]
		if a.Path != test.path {
			t.Fatalf("unexpected request %v", a)
		}
		panelJSON(t, p, panelFixtureRequest(t, "POST", a.Path, string(a.Q)), test.want, "", nil)
		r, ok := p.z.manager.Get(test.id)
		if !ok || r.State != test.state || r.CPUs != test.cores || r.MemoryMB != test.mb {
			t.Fatalf("action %d returned %v %q %d %d", i, ok, r.State, r.CPUs, r.MemoryMB)
		}
	}
}
