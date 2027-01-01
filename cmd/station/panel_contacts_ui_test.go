package main

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"reflect"
	"testing"
)

// Execute the shipped editor and request helpers with a tiny DOM and a
// recording fetch. The Go handler receives the exact body it produced.
func runContactEditor(t *testing.T, record row, checks string) string {
	t.Helper()
	path, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required for the embedded contact editor")
	}
	js, err := panelAssets.ReadFile("panel/panel.js")
	if err != nil {
		t.Fatal(err)
	}
	var script bytes.Buffer
	script.WriteString(`"use strict";
const assert=require("node:assert/strict");
let focused,requests=[],reject=false,refreshCount=0;
const clearTimeout=()=>{},setTimeout=()=>{};
class Element{
 constructor(tag){this.tagName=tag.toUpperCase();this.children=[];this.attributes={};this.value="";this.disabled=false}
 append(...nodes){this.children.push(...nodes)}
 add(opt){this.append(opt)}
 replaceChildren(...nodes){this.children=nodes}
 remove(){const parent=all(content).find(el=>el.children.includes(this));assert(parent);parent.children.splice(parent.children.indexOf(this),1)}
 setAttribute(k,v){this.attributes[k]=String(v)}
 removeAttribute(k){delete this.attributes[k]}
 querySelector(cls){return all(this).find(el=>"."+el.className===cls)}
 set textContent(text){this.replaceChildren(text)}
 get textContent(){return this.children.map(c=>typeof c==="string"?c:c.textContent).join("")}
 get isConnected(){return all(content).includes(this)}
 focus(){focused=this}
 showModal(){this.open=true}
 close(){this.open=false}
}
class Option extends Element{constructor(label,value){super("option");this.textContent=label;this.value=value}}
const all=el=>el instanceof Element?[el,...el.children.flatMap(all)]:[];
const ids={};
const document={createElement:tag=>new Element(tag),getElementById:id=>ids[id]??=new Element(id)};
async function fetch(url,options){
 assert.equal(url,"/api/workspaces/ws02/contacts");
 assert.equal(options.method,"POST");
 assert.equal(options.headers["Content-Type"],"application/json");
 assert.equal(options.headers["X-Local-Panel"],"1");
 requests.push(options.body);
 return {ok:!reject,json:async()=>reject?{error:{code:"BAD_REQUEST"}}:{}};
}
async function refresh(){refreshCount++}
`)
	for _, pair := range [][2]string{{"const $ =", "const resourceFields = "}, {"function contacts(rec){", "function resources(rec){"}} {
		start, end := bytes.Index(js, []byte(pair[0])), bytes.Index(js, []byte(pair[1]))
		if start < 0 || end <= start {
			t.Fatal("missing embedded panel code", pair)
		}
		script.Write(js[start:end])
	}
	script.WriteString("const record=")
	if err := json.NewEncoder(&script).Encode(record); err != nil {
		t.Fatal(err)
	}
	script.WriteString(`;
const section=i=>all(content).filter(el=>el.tagName==="SECTION")[i];
const entries=i=>all(section(i)).filter(el=>el.tagName==="FIELDSET");
const pick=(el,tag)=>all(el).find(child=>child.tagName===tag);
const control=(entry,label)=>{
 const box=all(entry).find(el=>el.tagName==="LABEL"&&el.children[0]===label);
 assert(box,"missing "+label);
 return box.children[1];
};
const press=(root,label)=>{
 const b=all(root).find(el=>el.tagName==="BUTTON"&&el.textContent===label);
 assert(b&&!b.disabled,"disabled "+label);
 b.onclick();
};
const type=(el,value)=>{el.value=value;el.oninput()};
const choose=(el,value)=>{assert(el.children.some(opt=>opt.value===value));el.value=value;el.onchange()};
const options=el=>el.children.map(o=>o.value);
const save=()=>pick(content,"FORM").onsubmit({preventDefault(){}});
const message=()=>content.querySelector(".wx-roster-error").textContent;
const warn=(entry)=>entry.querySelector(".wx-member-warning").textContent;
const members=entry=>pick(entry,"TEXTAREA");
const shown=entry=>entry.querySelector(".wx-member-preview").children.slice(1).map(el=>el.textContent);
const assistant=entry=>control(entry,"助手");
const model=entry=>control(entry,"模型（可选）");
const effort=entry=>control(entry,"推理强度");
(async()=>{
 const frozen=JSON.stringify(record);
 contacts(record);
 assert(dialog.open);
 assert.equal(entries(0).length,record.contacts.length);
 assert.equal(entries(1).length,record.groups.length);
`)
	script.WriteString(checks)
	script.WriteString(`
 assert.equal(JSON.stringify(record),frozen,"edited the loaded record in place");
 process.stdout.write(requests.at(-1)||"");
})().catch(err=>{console.error(err);process.exitCode=1});
`)
	cmd := exec.Command(path, "-")
	cmd.Stdin = &script
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("embedded contact editor: %v\n%s", err, out)
	}
	return string(out)
}

func contactEditorFixture(t *testing.T) *panelComputeFixture {
	t.Helper()
	f := newPanelComputeFixture(t, false)
	f.p.enqueueBridge = func(func()) {}
	f.call("POST", "/ws02/contacts", `{
 "contacts":[{"name":"主控","agent":"claude","model":"Mixed","effort":"xhigh"},{"name":"备用|号","agent":"codex","model":"Saved","effort":"ultra"}],
 "groups":[{"name":"保留|组","self":"＠小号","members":["甲、乙","丙，丁","分;隔","竖|线","@旧昵称"],"agent":"codex","model":"Pinned","effort":"minimal"},
 {"name":"项目组","self":"小助手","members":["原成员"],"agent":"claude","model":"Old","effort":"high"}]
 }`, 200)
	return f
}

func TestPanelContactsFormRoundTrip(t *testing.T) {
	f := contactEditorFixture(t)
	before := f.list()["ws02"]
	payload := runContactEditor(t, before, `
 const [main,backup]=entries(0),[old,room]=entries(1);
 assert(control(old,"每行一个，保留昵称中的标点").checked);
 assert.deepEqual(shown(old),record.groups[0].members);
 assert.equal(control(old,"小号在群里的昵称").value,"＠小号");
 assert.equal(control(backup,"联系人备注名").value,"备用|号");
 assert.equal(control(old,"群名（不带人数）").value,"保留|组");
 assert.deepEqual(options(effort(main)),["","low","medium","high","xhigh","max"]);
 assert.deepEqual(options(effort(backup)),["","minimal","low","medium","high","xhigh","max","ultra"]);
 choose(assistant(main),"codex");
 assert.equal(model(main).value,"");
 assert.equal(effort(main).value,"");
 assert.equal(model(backup).value,"Saved");
 assert.equal(effort(backup).value,"ultra");
 assert.equal(model(room).value,"Old");
 assert.equal(effort(room).value,"high");
 choose(effort(main),"minimal");
 type(model(main),"TEST-Model.1");
 choose(assistant(room),"codex");
 assert.equal(model(room).value,"");
 assert.equal(effort(room).value,"");
 assert.equal(model(old).value,"Pinned");
 assert.equal(effort(old).value,"minimal");
 assert.equal(effort(main).value,"minimal");
 type(members(room)," 甲 ,乙，，丙、丁;戊；己\n庚🙂\n ");
 assert.deepEqual(shown(room),["甲","乙","丙","丁","戊","己","庚🙂"]);
 assert.match(warn(room),/庚🙂.*表情/);
 assert(members(room).attributes["aria-describedby"].includes(room.querySelector(".wx-member-preview").id));
 reject=true;
 await save();
 assert.equal(requests.length,1);
 assert(dialog.open&&!pick(content,"FORM").inert);
 assert.equal(refreshCount,0);
 assert.match(message(),/保留/);
 assert.equal(members(room).value," 甲 ,乙，，丙、丁;戊；己\n庚🙂\n ");
 assert.equal(model(main).value,"TEST-Model.1");
 assert.equal(effort(main).value,"minimal");
 reject=false;
 await Promise.all([save(),save()]);
 assert.equal(requests.length,2);
 assert.equal(requests[0],requests[1]);
 assert.equal(refreshCount,1);
 assert(!dialog.open);
 const body=JSON.parse(requests[1]);
 assert.deepEqual(body.contacts[0],{name:"主控",agent:"codex",model:"test-model.1",effort:"minimal"});
 assert.deepEqual(body.contacts[1],record.contacts[1]);
 assert.deepEqual(body.groups[0],record.groups[0]);
 assert.deepEqual(body.groups[1],{name:"项目组",self:"小助手",members:shown(room),agent:"codex"});
 `)
	f.call("POST", "/ws02/contacts", payload, 200)
	after := f.call("GET", "/ws02", "", 200)
	var expected row
	if err := json.Unmarshal([]byte(payload), &expected); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"contacts", "groups"} {
		if !reflect.DeepEqual(after[k], expected[k]) {
			t.Fatalf("saved %s differs from the submitted form: %v", k, after[k])
		}
	}
	for _, tc := range []struct {
		room, sender string
		ok           bool
	}{
		{"项目组", "甲", true}, {"项目组", "乙", true}, {"项目组", "庚🙂", true}, {"项目组", "庚", false},
		{"项目组", "原成员", false}, {"项目组", "外人", false}, {"保留|组", "甲、乙", true},
		{"保留|组", "甲", false}, {"保留|组", "分;隔", true}, {"保留|组", "旧昵称", true},
	} {
		route, err := f.p.z.manager.Resolve("ws02", tc.room, tc.sender)
		if (err == nil) != tc.ok || tc.ok && route.Agent != "codex" {
			t.Fatal("wrong saved sender or agent", tc, route, err)
		}
	}
	r, err := f.p.z.manager.Resolve("ws02", "主控", "")
	if err != nil || r.Agent != "codex" || r.Model != "test-model.1" || r.Effort != "minimal" {
		t.Fatal("wrong private profile", r, err)
	}
	// Reopen the actual server record, then explicitly re-save it for a
	// possible pending control-file sync. There must be no hidden edits.
	again := runContactEditor(t, after, `
 assert.equal(model(entries(0)[0]).value,"test-model.1");
 assert.equal(effort(entries(0)[0]).value,"minimal");
 assert.deepEqual(shown(entries(1)[0]),record.groups[0].members);
 assert.deepEqual(shown(entries(1)[1]),record.groups[1].members);
 await save();
 assert.equal(requests.length,1);
 `)
	if payload != again {
		t.Fatalf("round trip mutated saved data\n%s\n%s", payload, again)
	}
	f.call("POST", "/ws02/contacts", again, 200)
}

func TestPanelContactsValidation(t *testing.T) {
	f := contactEditorFixture(t)
	runContactEditor(t, f.call("GET", "/ws02", "", 200), `
 const [main,backup]=entries(0),[old,room]=entries(1);
 const bad=async(el,value,pattern)=>{
   const original=el.value;
   type(el,value);
   await save();
   assert(dialog.open&&requests.length===0);
   assert.equal(focused,el);
   assert.match(message(),pattern);
   assert.equal(el.attributes["aria-invalid"],"true");
   assert.equal(el.attributes["aria-errormessage"],content.querySelector(".wx-roster-error").id);
   type(el,original);
   assert.equal(message(),"");
   assert(!el.attributes["aria-invalid"]);
 };
 await bad(control(backup,"联系人备注名"),"主控",/重复/);
 await bad(control(room,"群名（不带人数）"),"备用|号",/重复/);
 await bad(control(room,"群名（不带人数）"),"项目组（5）",/括号/);
 await bad(control(room,"小号在群里的昵称"),"＠小号",/去掉开头/);
 await bad(members(room)," ,；、\n ",/1 至 10/);
 await bad(members(room),"甲、@乙",/去掉开头/);
 await bad(members(room),"Alice；alice",/重复/);
 await bad(members(room),"İ，i\u0307",/重复/);
 await bad(members(old),members(old).value+"\n旧昵称",/重复/);
 await bad(members(room),"名".repeat(33),/32/);
 await bad(members(room),"甲/乙",/斜杠/);
 await bad(members(room),"甲乙丙丁戊己庚辛壬癸子".split("").join("、"),/1 至 10/);
 await bad(model(main),".bad",/模型名/);
 await bad(model(room),"a".repeat(65),/模型名/);
 assert.equal(entries(1)[1],room);
 const literal=control(room,"每行一个，保留昵称中的标点");
 type(members(room),"含，标点\n含；分号");
 assert.deepEqual(shown(room),["含","标点","含","分号"]);
 literal.checked=true;
 literal.onchange();
 assert.deepEqual(shown(room),["含，标点","含；分号"]);
 type(members(room),"<b>昵称");
 assert.deepEqual(shown(room),["<b>昵称"]);
 assert.equal(pick(room,"B"),undefined);
 for(let i=2;i<5;i++){
   press(section(1),"添加群");
   const entry=entries(1)[i];
   type(control(entry,"群名（不带人数）"),"组"+i);
   type(control(entry,"小号在群里的昵称"),"小号");
 }
 for(const entry of entries(1))type(members(entry),Array.from({length:10},(_,i)=>"名".repeat(31)+i).join("\n"));
 await save();
 assert.equal(requests.length,0);
 assert.match(message(),/4096/);
 assert.equal(entries(1).length,5);
 assert(pick(section(1),"BUTTON").disabled);
 `)
}

func TestPanelContactsAddRemove(t *testing.T) {
	f := contactEditorFixture(t)
	payload := runContactEditor(t, f.list()["ws02"], `
 const [main,backup]=entries(0),[old,room]=entries(1);
 press(backup,"移除");
 assert.equal(entries(0).length,1);
 assert(pick(main,"BUTTON").disabled);
 assert.equal(focused,control(main,"联系人备注名"));
 assert.match(pick(main,"LEGEND").textContent,/主控/);
 for(let i=1;i<5;i++){
   press(section(0),"添加联系人");
   assert.equal(focused,control(entries(0)[i],"联系人备注名"));
   type(focused,"同事"+i);
 }
 assert(pick(section(0),"BUTTON").disabled);
 assert.equal(entries(0).length,5);
 press(main,"移除");
 assert.match(pick(entries(0)[0],"LEGEND").textContent,/主控/);
 assert(!pick(section(0),"BUTTON").disabled);
 press(old,"移除");
 press(room,"移除");
 assert.equal(entries(1).length,0);
 press(section(1),"添加群");
 const group=entries(1)[0];
 type(control(group,"群名（不带人数）"),"新群");
 type(control(group,"小号在群里的昵称"),"小号");
 const literal=control(group,"每行一个，保留昵称中的标点");
 literal.checked=true;
 literal.onchange();
 type(members(group),"甲，乙\n戊;己");
 choose(assistant(group),"codex");
 type(model(group),"Example");
 choose(effort(group),"ultra");
 choose(assistant(group),"claude");
 assert.equal(model(group).value,"");
 assert.equal(effort(group).value,"");
 assert(!options(effort(group)).includes("ultra"));
 type(model(group),"Another-Model");
 choose(effort(group),"max");
 await save();
 assert.equal(requests.length,1);
 const data=JSON.parse(requests[0]);
 assert.equal(data.contacts[0].name,"同事1");
 assert.equal(data.contacts.length,4);
 assert.deepEqual(data.groups,[{name:"新群",self:"小号",members:["甲，乙","戊;己"],agent:"claude",model:"another-model",effort:"max"}]);
 `)
	f.call("POST", "/ws02/contacts", payload, 200)
	for _, tc := range []struct {
		peer, sender string
		ok           bool
	}{
		{"主控", "", false}, {"同事1", "", true}, {"项目组", "原成员", false},
		{"新群", "甲，乙", true}, {"新群", "甲", false}, {"新群", "戊;己", true},
	} {
		_, err := f.p.z.manager.Resolve("ws02", tc.peer, tc.sender)
		if (err == nil) != tc.ok {
			t.Fatalf("unexpected authorization for %v: %v", tc, err)
		}
	}
}
