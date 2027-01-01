package main

import "testing"

func TestPanelGroupSelfCheck(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	f.call("POST", "/ws02/contacts", `{"contacts":[{"name":"私聊甲","agent":"claude"}],"groups":[{"name":"运营群","self":"运营","members":["小张","运营"],"agent":"claude"},{"name":"独立群","self":"Bot","members":["bot"],"agent":"claude"},{"name":"资料组","self":"＠小助理","members":["@甲、乙","李四"],"agent":"codex","model":"picked","effort":"high"}]}`, 200)
	applyPanelCommProfile(t, f.p, "group")
	if err := f.p.z.allowFiles(false); err != nil {
		t.Fatal(err)
	}
	if err := f.p.z.selectStation(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	runPanelPage(t, f.p, `
  assert(!selected.files);
  for(const id of ["dispatch","run","zip","join","workspaceOutput"])assert($(id).disabled&&$(id).hidden);
  await click($("groupRun"));
  const [room,member]=content.querySelectorAll("select"),submit=find("发送模拟自检");
  assert(!room.value&&member.disabled&&submit.disabled);
  choose(room,"独立群");
  assert(!member.value&&member.disabled&&submit.disabled);
  assert.match(content.textContent,/小号以外/);
  choose(room,"运营群");assert.equal(member.value,"小张");
  choose(room,"资料组");assert(!member.value&&submit.disabled);
  choose(member,"甲、乙");
  assert.match(content.textContent,/甲、乙.*资料组.*@小助理/);
  assert(!content.textContent.includes("私聊甲"));
  await click(submit);
  const log=$("events").textContent;
  assert.match(log,/甲、乙：算力站自检已完成。/,log+" "+$("notice").textContent);
  assert.match(log,/run → jobs → wait/);
  assert(!dialog.open&&!selected.pending&&!selected.notices&&!$("groupRun").disabled);
  assert(!trace.some(r=>r.path==="/lab/download"));
  const [msg]=calls("message");
  assert.equal(calls("message").length,1);
  assert.deepEqual(msg.body.message,{id:msg.body.message.id,title:"资料组(3)",side:"L",sender:"甲、乙",text:"@小助理 请检查电脑状态"});
  assert.equal(msg.headers["X-Local-Station"],"2");
  assert.equal(calls("compute")[0].headers["X-Local-Station"],"2");
  const id=msg.data.id;
  assert.equal(calls("assistant")[0].data.choice.model,"picked");
  assert.deepEqual(calls("compute").map(r=>r.body),[{op:"compute",id,task:"自检",mode:"background"}]);
  assert.deepEqual(calls("wait").map(r=>r.data.slot),[2]);
  for(const r of calls("dispatch-peek")){
    assert.equal(r.data.to,"资料组");assert.equal(r.data.request,id);
    assert(r.data.parts[0].startsWith("甲、乙：")&&!r.data.attachment);
  }
  assert.deepEqual(calls("drain").map(r=>r.body.delivery[0].title),["资料组(3)","资料组(3)"]);
  for(const r of trace.filter(r=>r.body?.op&&r.body.op!=="status")){
    assert.equal(r.headers["X-Local-Comm"],selected.comm);
    assert.equal(r.headers["X-Local-Allocation"],selected.allocation);
  }
 `)
}

// Change the saved roster or the selected computer after the dialog opens.
// No simulated time may pass on behalf of that stale selection.
func TestPanelGroupSelectionChanged(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	runPanelPage(t, f.p, `
  await click($("groupRun"));
  const roster=get(selected.comm),group=roster.groups[0];
  assert.match(content.textContent,/张三.*项目组.*@助手/);
  await change(roster,"contacts",{contacts:roster.contacts,groups:[{...group,members:["李四"]}]});
  await click(find("发送模拟自检"));
  assert(!dialog.open);assert.match($("notice").textContent,/重新选择/);
  await click($("groupRun"));assert.match(content.textContent,/李四/);
  await eventCall("select",{slot:2});
  await click(find("发送模拟自检"));
  assert.equal(selected.slot,2);
  assert(!dialog.open);assert.match($("notice").textContent,/重新选择/);
  for(const op of ["advance","message","compute","assistant","drain"])assert.equal(calls(op).length,0,op);
  await click($("groupRun"));assert.match(content.textContent,/2 号算力站/);
  await click(find("发送模拟自检"));
  assert.equal(calls("message")[0].body.message.sender,"李四");
  assert.match($("events").textContent,/李四：算力站自检已完成。/);
  assert.equal(calls("wait")[0].data.slot,2);
  await click($("run"));
  assert.equal(calls("message")[1].body.message.title,"主控");
  assert.equal(calls("compute")[1].headers["X-Local-Station"],"2");
  assert.match($("events").textContent,/给「主控」的回执/);
  assert.match($("events").textContent,/run → jobs → wait/);
  assert(!selected.pending&&!selected.notices);
 `)
}

func TestPanelGroupReceiptsAfterReload(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	applyPanelCommProfile(t, f.p, "group")
	runPanelPage(t, f.p, `
  const q=await eventCall("message",{message:{id:"before-reload",title:"项目组(2)",side:"L",sender:"张三",text:"@助手 自检"}});
  assert.equal(q.action,"forward");
  assert(!calls("drain").length);
 `)
	// Reload separately at each delivery boundary. A task finishing before
	// its first receipt is seen can legitimately retire the early notice.
	const review = `
  assert($("groupRun").disabled);
  await click($("review"));
  const note=calls("dispatch-peek")[0].data;
  assert.equal(note.to,"项目组");
  await click(find("模拟确认"));
  assert(!dialog.open);
  assert.deepEqual(calls("drain").map(r=>r.body.delivery[0].title),["项目组(2)"]);
  for(const op of ["message","compute","act"])assert(!calls(op).length);
 `
	runPanelPage(t, f.p, review+`
  assert.equal(note.kind,"ack");assert.deepEqual(note.parts,["张三：已开始处理"]);
  assert(selected.pending&&!selected.notices);
  const r=await eventCall("act",{id:note.request,task:"自检"});
  assert.equal(r.action,"completed");
 `)
	runPanelPage(t, f.p, review+`
  assert.equal(note.action,"outbox");assert.deepEqual(note.parts,["张三：算力站自检已完成。"]);
  assert($("review").hidden&&!$("groupRun").disabled&&!selected.pending&&!selected.notices);
 `)
}

func TestPanelGroupStationChangedDuringRun(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	p := f.p
	allocation := p.allocationHeader()
	if err := p.z.selectStation(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	request := func(body string, slots ...string) row {
		r := panelFixtureRequest(t, "POST", panelEventPath, body)
		r.Header.Set("X-Local-Comm", "ws02")
		r.Header.Set("X-Local-Allocation", allocation)
		for _, id := range slots {
			r.Header.Add("X-Local-Station", id)
		}
		var out row
		if len(slots) == 1 && slots[0] == "2" {
			panelJSON(t, p, r, 200, "", &out)
		} else {
			panelJSON(t, p, r, 409, "STALE_ROUTE", nil)
		}
		return out
	}
	const text = `{"op":"message","message":{"title":"项目组(2)","id":"g","side":"L","sender":"张三","text":"@助手 自检"}}`
	for _, slots := range [][]string{{"1"}, {"2", "2"}, {""}, {"02"}, {"0"}} {
		request(text, slots...)
	}
	if len(p.z.turns) != 0 || len(p.z.dispatch.notes) != 0 {
		t.Fatal("stale group message created work")
	}
	msg := request(text, "2")
	id := msg["id"].(string)
	request(`{"op":"assistant","id":"`+id+`","assistant":{}}`, "2")
	compute := `{"op":"compute","id":"` + id + `","mode":"background","task":"自检"}`
	request(compute, "1")
	if len(p.z.slots) != 0 || !p.z.turns[id].canCompute {
		t.Fatal("stale check started a worker or lost the request")
	}
	if result := request(compute, "2"); result["action"] != "submitted" || result["slot"] != float64(2) {
		t.Fatal("pinned station submission failed", result)
	}
}
