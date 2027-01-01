package main

import (
	"reflect"
	"testing"

	"wscompute/workspace"
)

func TestPanelCommFeaturesCreate(t *testing.T) {
	p := emptyPanelFixture(t)
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelCollectionPath, `{"name":"工作区"}`), 202, "", nil)
	m := p.z.manager
	snapshots := row{"both": panelCommSnapshot(t, p)}
	for _, tc := range []struct {
		key   string
		flags workspace.Features
	}{
		{"off", workspace.Features{}},
		{"private", workspace.Features{Comm: true, Private: true}},
		{"group", workspace.Features{Comm: true, Group: true}},
	} {
		m.SetFeatures(tc.flags)
		snapshots[tc.key] = panelCommSnapshot(t, p)
	}
	posts := runPanelComm(t, snapshots, `
  for(const sample of [snapshots.both,{...snapshots.both,host:{capacity:snapshots.both.host.capacity}},snapshots.private]){
    await load(sample);open();
    assert.equal(target().value,"ws01");
    assert.equal(fieldByName("微信联系人备注名").value,"主控");
    assert.equal(fieldByName("自动配对会话通道").checked,true);
  }
  assert.match($("summary").textContent,/仅启用私聊/);
  await load(snapshots.off);
  assert.match($("summary").textContent,/未启用通讯区/);
  kind="comm";render();
  assert.match($("cards").textContent,/未启用通讯区/);
  assert.equal($("cards").querySelectorAll("button").length,0);
  create("comm");assert.equal(editor(),undefined);
  create("work");
  assert.deepEqual(fieldByName("类型").options.map(o=>o.value),["work"]);
  kind="all";
  await load(snapshots.group);open();
  assert.equal(fieldByName("微信联系人备注名"),undefined);
  assert.match(editor().textContent,/仅启用群聊/);
  assert.equal(posts.length,0);
  await editor().send();
  assert.deepEqual(posts[0],{role:"comm",target:"ws01",name:"通讯测试",cpus:1,memoryMB:3072,orcalink:true});
`)
	if len(posts) != 1 {
		t.Fatalf("unexpected creation requests %d", len(posts))
	}
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelCollectionPath, string(posts[0])), 202, "", nil)
	r, ok := m.Get("ws02")
	if !ok || r.Link == nil || !r.Link.Paired || r.Xfer == nil || r.Xfer.Enabled || r.Xfer.Keyed || len(r.Contacts) != 1 || r.Contacts[0].Name != "主控" {
		t.Fatal("unexpected stored defaults for a group-only communication area")
	}
	if _, err := m.Resolve("ws02", "主控", ""); err == nil {
		t.Fatal("inactive default contact gained private access")
	}
}

func applyPanelCommProfile(t *testing.T, p *localPanel, kind string) {
	t.Helper()
	f := &collectionFlow{t, p.z}
	profile := "COMM=" + kind + "\nCOMPUTE=task\nCOMPUTE_STATIONS=3\n"
	result := f.send(pollCommand(string(nativeJSON(row{"hostLimits": profile}))), "admin")
	if result["ok"] != true || p.z.hostContactsPending() {
		t.Fatalf("incomplete synthetic refresh: %#v", result)
	}
}

func TestPanelCommFeaturesRoster(t *testing.T) {
	for _, kind := range []string{"group", "private", "off"} {
		t.Run(kind, func(t *testing.T) {
			f := newPanelComputeFixture(t, false)
			const roster = `{"contacts":[{"name":"隐藏私聊","agent":"codex","model":"qA-Model","effort":"minimal"}],"groups":[{"name":"隐藏群","self":"助手","members":["甲、乙","丙"],"agent":"claude","model":"Local","effort":"high"}]}`
			f.call("POST", "/ws02/contacts", roster, 200)
			m := f.p.z.manager
			before, _ := m.Get("ws02")
			applyPanelCommProfile(t, f.p, kind)
			sample := panelCommSnapshot(t, f.p)
			posts := runPanelComm(t, row{"sample": sample, "kind": kind}, `
  const mode=snapshots.kind;
  const raw=snapshots.sample.list.find(x=>x.role==="comm");
  const frozen=JSON.stringify(raw);
  await load(snapshots.sample);
  const rec=get("ws02");
  if(mode!=="off")assert(selected.files&&selected.linked&&selected.allocation&&selected.mode==="auto");
  assert.deepEqual(downloadPeers,mode==="private"?["隐藏私聊"]:[]);
  if(mode==="off"){
    assert.match($("cards").textContent,/未启用通讯区/);
    assert.doesNotMatch($("cards").textContent,/原工作区已拆除/);
  }
  if(mode!=="private"){
    assert.equal(rec.contacts.length,0);
    assert.match($("guide").textContent,mode==="group"?/仅启用群聊/:/未启用通讯区/);
    for(const id of ["dispatch","run","zip","join","workspaceOutput"])assert($(id).hidden,id);
    for(const id of ["dispatch","run","zip","join","workspaceOutput"])assert($(id).disabled,id);
  }
  if(mode!=="group")assert.equal(rec.groups.length,0);
  assert.equal($("groupRun").hidden,mode!=="group");
  assert.equal($("groupRun").disabled,mode!=="group");
  contacts(rec);
  if(mode==="off"){
    assert.equal(editor(),undefined);
    assert.doesNotMatch(content.textContent,/隐藏私聊|隐藏群/);
  }else{
    assert.equal(content.querySelectorAll("section").length,1);
    const group=mode==="group";
    const label=group?"群名（不带人数）":"联系人备注名";
    assert.equal(fieldByName(group?"联系人备注名":"群名（不带人数）"),undefined);
    const input=fieldByName(label);
    const save=()=>editor().onsubmit({preventDefault(){}});
    input.value=group?"隐藏私聊":"隐藏群";
    await save();assert.equal(posts.length,0);
    assert.match(editor().querySelector(".wx-roster-error").textContent,/重复/);
    input.value=group?"新项目群":"新联系人";
    await save();
    const kept=group?"contacts":"groups";
    assert.deepEqual(posts[0][kept],raw[kept]);
  }
  assert.equal(JSON.stringify(raw),frozen);
`)
			if kind == "off" {
				if len(posts) != 0 {
					t.Fatal("disabled host saved a roster")
				}
			} else {
				if len(posts) != 1 {
					t.Fatalf("expected one roster update, got %d", len(posts))
				}
				f.call("POST", "/ws02/contacts", string(posts[0]), 200)
			}
			after, _ := m.Get("ws02")
			if kind != "private" && !reflect.DeepEqual(before.Contacts, after.Contacts) || kind != "group" && !reflect.DeepEqual(before.Groups, after.Groups) {
				t.Fatal("saving one enabled list changed an inactive list")
			}
			if kind == "private" && after.Contacts[0].Name != "新联系人" || kind == "group" && after.Groups[0].Name != "新项目群" {
				t.Fatal("active roster did not change")
			}
			_, direct := m.Resolve("ws02", after.Contacts[0].Name, "")
			_, group := m.Resolve("ws02", after.Groups[0].Name, "甲、乙")
			if (direct == nil) != (kind == "private") || (group == nil) != (kind == "group") {
				t.Fatal("permissions changed across a single-channel save", direct, group)
			}
			applyPanelCommProfile(t, f.p, "private,group")
			restored, _ := m.Get("ws02")
			if !reflect.DeepEqual(restored.Contacts, after.Contacts) || !reflect.DeepEqual(restored.Groups, after.Groups) {
				t.Fatal("restored roster differs")
			}
			posts = runPanelComm(t, row{"sample": panelCommSnapshot(t, f.p)}, `
  await load(snapshots.sample);contacts(get("ws02"));
  assert.equal(content.querySelectorAll("section").length,2);
  assert.deepEqual(downloadPeers,[get("ws02").contacts[0].name]);
  assert.equal(fieldByName("联系人备注名").value,get("ws02").contacts[0].name);
  assert.equal(fieldByName("群名（不带人数）").value,get("ws02").groups[0].name);
`)
			if len(posts) != 0 {
				t.Fatal("viewing the restored list must not modify it")
			}
		})
	}
}
