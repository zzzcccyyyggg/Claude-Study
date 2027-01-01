package main

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"testing"

	"wscompute/workspace"
)

// Exercise the code embedded in the executable. Carry the real form payloads
// into the in-memory handler, including one imported locale outside the demo.
func TestPanelRegionForm(t *testing.T) {
	js, err := panelAssets.ReadFile("panel/panel.js")
	if err != nil {
		t.Fatal(err)
	}
	path, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is needed to execute the embedded panel JavaScript")
	}
	var script bytes.Buffer
	script.WriteString(`"use strict";
const assert=require("node:assert/strict");
let fields={},group={},lastForm,kind,items=[],sent=[],focused;
const roles={work:"工作区",comm:"通讯区"},states={running:"运行中"};
const $=()=>({replaceChildren(){}});
const Option=function(name,value){this.name=name;this.value=value};
const node=(tag,css,...children)=>({tag,css,children,append(...a){this.children.push(...a)},
  setAttribute(k,v){this[k]=v},closest(k){assert.equal(k,"details");return group}});
const hint=s=>node("p","hint",s),small=s=>node("small","",s),button=t=>node("button","",t);
const form=(label,send,...nodes)=>(lastForm={label,send,nodes});
const show=()=>{};
const request=(path,q)=>{sent.push({path,q});return {id:"ws01",state:"running"}};
const change=(rec,path,q)=>request("/api/workspaces/"+rec.id+"/"+path,q);
function field(label,type,value,options=[]){
  const el={
    get value(){return this.v},
    set value(q){this.v=type==="select"&&!this.options.some(o=>o.value===q)?"":String(q)},
    options:options.map(([k,s])=>new Option(s,k)),
    replaceChildren(...all){this.options=all;this.value=all[0]?.value||""},
    setAttribute(k,v){this[k]=v},removeAttribute(k){delete this[k]},
    focus(){focused=label}
  };
  el.value=value;
  fields[label]=el;
  return {el,box:node("label","",label,el)};
}
`)
	for _, bounds := range [][2]string{
		{"const resourceFields =", "function remove(rec)"},
		{"const defaultRegion=", "function workspacePort(rec)"},
	} {
		i, j := bytes.Index(js, []byte(bounds[0])), bytes.Index(js, []byte(bounds[1]))
		if i < 0 || j <= i {
			t.Fatalf("missing panel functions %q", bounds)
		}
		script.Write(js[i:j])
	}
	script.WriteString(`
(async()=>{
  const choose=(label,value)=>{
    const el=fields[label];
    el.value=value;
    assert.equal(el.value,value);
    el.onchange?.();
  };
  const search=text=>{fields.搜时区.value=text;fields.搜时区.oninput()};
  create("work");
  fields.显示名.value="默认工作区";
  await lastForm.send();
  assert.equal(Object.hasOwn(sent.pop().q,"identity"),false);
  fields.显示名.value="分析工作区";
  assert.equal(fields.时区.options.length,7);
  assert.equal(fields.语言环境.options.length,5);
  assert.equal(fields.桌面分辨率.options.length,6);
  search("ASIA 北京");
  assert.deepEqual(fields.时区.options.map(o=>o.value),["Asia/Shanghai","America/Los_Angeles"]);
  assert.equal(fields.时区.value,"America/Los_Angeles");
  choose("时区","Asia/Shanghai");
  search("找不到");
  assert.deepEqual(fields.时区.options.map(o=>o.value),["Asia/Shanghai"]);
  search("  ");
  assert.equal(fields.时区.options.length,7);
  assert.equal(fields.时区.value,"Asia/Shanghai");
  choose("语言环境","zh_CN.UTF-8");
  choose("桌面分辨率","other");
  for(const bad of ["","0800x600","799x600","800x599","3841x2160","3840x2161","1440X900","1440x900!"]){
    group={open:false};focused="";
    fields.自定义分辨率.value=bad;
    await assert.rejects(lastForm.send(),e=>{
      assert.match(e.feedback.textContent,/分辨率/);
      assert.equal(e.feedback.role,"alert");
      assert.equal(e.feedback.id,fields.自定义分辨率["aria-errormessage"]);
      assert.equal(fields.自定义分辨率["aria-invalid"],"true");
      fields.自定义分辨率.oninput();
      assert.equal(e.feedback.textContent,"");
      assert.equal(fields.自定义分辨率["aria-invalid"],undefined);
      return true;
    });
    assert.equal(sent.length,0);
    assert.equal(group.open,true);
    assert.equal(focused,"自定义分辨率");
  }
  for(const ok of ["800x600","3840x2160"," 1440x900 "]){
    fields.自定义分辨率.value=ok;
    await lastForm.send();
    assert.equal(sent.at(-1).q.identity.screen,ok.trim());
  }
  const work=sent.pop();
  sent=[];
  assert.equal(work.path,"/api/workspaces");
  assert.deepEqual(work.q.identity,{timezone:"Asia/Shanghai",locale:"zh_CN.UTF-8",screen:"1440x900"});
  items=[{id:"ws01",role:"work",name:"工作区",state:"running"}];
  create("comm");
  fields.显示名.value="示例通讯区";
  choose("桌面分辨率","1280x720");
  await lastForm.send();
  const comm=sent.pop();
  assert.deepEqual(comm.q.identity,{screen:"1280x720"});
  assert.equal(comm.q.target,"ws01");
  const imported={configured:true,timezone:"Europe/Paris",locale:"fr_FR.UTF-8",screen:"1440x900",machineIdSet:true};
  language({id:"ws01",role:"work",identity:imported});
  assert.match(regionSummary(imported),/已单独设置/);
  assert.match(regionSummary({...imported,machineIdSet:false}),/未单独设置/);
  assert.ok(!regionSummary({...imported,machineIdSet:undefined}).includes("机器标识"));
  assert.equal(fields.时区.value,"Europe/Paris");
  assert.equal(fields.语言环境.value,"fr_FR.UTF-8");
  assert.equal(fields.自定义分辨率.value,"1440x900");
  assert.equal(fields.桌面分辨率.value,"other");
  choose("桌面分辨率","1920x1080");
  await lastForm.send();
  const patch=sent.pop();
  assert.equal(patch.path,"/api/workspaces/ws01/identity");
  assert.deepEqual(patch.q,{screen:"1920x1080"});
  choose("时区","UTC");
  choose("语言环境","en_US.UTF-8");
  await lastForm.send();
  const changeAll=sent.pop();
  assert.deepEqual(changeAll.q,{timezone:"UTC",locale:"en_US.UTF-8",screen:"1920x1080"});
  assert.equal(panelZones.length,7);
  assert.equal(panelLocales.length,5);
  process.stdout.write(JSON.stringify({work:work.q,comm:comm.q,patch:patch.q,changeAll:changeAll.q}));
})().catch(e=>{console.error(e);process.exitCode=1});
`)
	cmd := exec.CommandContext(t.Context(), path, "-")
	cmd.Stdin = &script
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("panel region form: %v\n%s", err, out)
	}
	var payloads struct{ Work, Comm, Patch, ChangeAll json.RawMessage }
	if err = json.Unmarshal(out, &payloads); err != nil {
		t.Fatal(err)
	}

	p := emptyPanelFixture(t)
	post := func(suffix string, body json.RawMessage, status int) {
		t.Helper()
		panelJSON(t, p, panelFixtureRequest(t, "POST", panelCollectionPath+suffix, string(body)), status, "", nil)
	}
	check := func(id, tz, locale, screen string, configured bool) {
		t.Helper()
		got, err := p.z.manager.LocaleStatus(id)
		want := workspace.LocaleSummary{Timezone: tz, Locale: locale, Screen: screen, Configured: configured}
		if err != nil || got.Identity != want {
			t.Fatalf("%s locale: %+v, want %+v: %v", id, got, want, err)
		}
	}
	empty := json.RawMessage(`{}`)
	post("", payloads.Work, 202)
	post("", payloads.Comm, 202)
	check("ws01", "Asia/Shanghai", "zh_CN.UTF-8", "1440x900", true)
	check("ws02", "America/Los_Angeles", "C.UTF-8", "1280x720", true)
	post("/ws01/identity", payloads.ChangeAll, 409)
	check("ws01", "Asia/Shanghai", "zh_CN.UTF-8", "1440x900", true)
	post("/ws01/stop", empty, 200)
	imported := json.RawMessage(`{"timezone":"Europe/Paris","locale":"fr_FR.UTF-8","screen":"1440x900"}`)
	if _, err := p.z.manager.SetLocaleJSON("ws01", imported, workspace.LocaleObservation{
		Timezones: []string{"Europe/Paris"}, Locales: []string{"fr_FR.utf8"},
	}); err != nil {
		t.Fatal(err)
	}
	post("/ws01/identity", payloads.Patch, 200)
	check("ws01", "Europe/Paris", "fr_FR.UTF-8", "1920x1080", true)
	post("/ws01/identity", imported, 400)
	check("ws01", "Europe/Paris", "fr_FR.UTF-8", "1920x1080", true)
	post("/ws01/identity", payloads.ChangeAll, 200)
	check("ws01", "UTC", "en_US.UTF-8", "1920x1080", true)
	post("/ws01/identity/clear", empty, 200)
	check("ws01", "America/Los_Angeles", "C.UTF-8", "1600x900", false)
	check("ws02", "America/Los_Angeles", "C.UTF-8", "1280x720", true)
}
