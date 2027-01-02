package main

import "testing"

// Change the active station between two HTTP requests as a second tab
// would. Recreate the entire page before recovery so no JS closure from
// the interrupted run can supply the request, station or submitted job.
func TestPanelTrialAfterStationChange(t *testing.T) {
	for _, tc := range []struct {
		name, button, stop, again string
	}{
		{"group-before-submit", "groupRun", "compute", "1"},
		{"group-after-submit", "groupRun", "jobs", "0"},
		{"direct-before-wait", "run", "wait", "0"},
		{"zip-after-submit", "zip", "jobs", "0"},
		{"csv-before-submit", "join", "compute", "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPanelComputeFixture(t, false)
			// A second tab may switch while a worker is still running in
			// multi mode. Single mode is required to refuse that switch
			// (TestSlotJobBusyStationCannotSwitch). Do not race the ZIP worker.
			if tc.again == "0" {
				if _, err := f.p.z.event(t.Context(), zoneInput{Op: "station-mode", Mode: "multi"}); err != nil {
					t.Fatal(err)
				}
			}
			runPanelPage(t, f.p, `
 const stop="`+tc.stop+`", key="`+tc.button+`", original=fetch;
 let swapped=false;
 fetch=async(path,req)=>{
   if(!swapped&&path==="/lab/event"&&JSON.parse(req.body).op===stop){
     swapped=true;
     await eventCall("select",{slot:2});
     req.want=409;
   }
   return original(path,req);
 };
 await click($(key));
 if(key==="groupRun")await click(find("发送模拟自检"));
 assert(swapped,$("events").textContent);
 assert.equal(selected.slot,2);
 assert.equal(selected.pending,1);
 assert.equal(calls(stop)[0].data.error?.code,"STALE_ROUTE");
 assert.equal(calls("compute").length,1);
 assert.equal(calls("assistant").length,1);
 assert(!selected.notices);
`)
			runPanelPage(t, f.p, `
 const count=`+tc.again+`,key="`+tc.button+`";
 assert.equal(selected.slot,2);
 const first=selected.trial;
 assert(first&&first.slot===1&&first.id,JSON.stringify(selected));
 await click($("review"));
 assert.match(content.textContent,/1 号/);
 assert(!find("继续原任务")||find("继续原任务").disabled);
 assert(!calls("compute").length&&!calls("wait").length&&!calls("message").length);
 dialog.close();
 await eventCall("select",{slot:1});
 await refresh();
 await click($("review"));
 await click(find("继续原任务"));
 const log=$("events").textContent+" "+$("notice").textContent;
 assert.equal(calls("compute").length,count,log);
 assert.equal(calls("wait").length,1,log);
 assert.equal(calls("wait")[0].data.slot,1);
 assert.equal(calls("wait")[0].data.id,first.id);
 if(!count)assert.equal(calls("wait")[0].body.id,first.job);
 assert.equal(calls("assistant").length,1);
 assert.deepEqual(calls("assistant")[0].body.assistant,{use_result:true});
 assert(!calls("message").some(x=>!x.body.message.text.startsWith("/取 ")));
 assert.equal(calls("message").length,key==="zip"?1:0);
 if(key==="join"||key==="zip"){
   assert(!$("downloads").hidden,log);
   await click($("downloads").querySelectorAll("button").find(b=>b.textContent==="模拟确认"));
 }else if(key==="groupRun"){
   assert.match(log,/张三：算力站自检已完成/);
   assert.equal(calls("drain")[0].body.delivery[0].title,"项目组(2)");
 }else{
   assert.match(log,/主控/);
 }
 assert(!selected.pending&&!selected.notices&&!selected.trial&&!$("groupRun").disabled,log);
`)
		})
	}
}

// Recreate both the Go session and the page. An in-flight worker is not
// assumed to survive termination, so test boundaries before submission and
// after the original wait has completed.
func TestPanelTrialStored(t *testing.T) {
	for _, phase := range []string{"start", "compute", "finish"} {
		t.Run(phase, func(t *testing.T) {
			f := newDownloadFixture(t)
			q := f.send(dispatchMsg("trial-resume", "请检查电脑状态"), "forward")
			id := q["id"].(string)
			if v := f.p.z.panelPendingTrial(); v != nil {
				t.Fatal("skipped early receipt", v)
			}
			ack := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
			f.send(zoneInput{Op: "ack", ID: ack["id"].(string)}, "ack")
			if phase != "start" {
				f.send(zoneInput{Op: "assistant", ID: id, Assistant: &assistantInput{}}, "assistant")
			}
			if phase == "finish" {
				job := f.send(zoneInput{Op: "compute", Task: "自检", ID: id, Mode: "background"}, "submitted")
				f.send(zoneInput{Op: "wait", ID: job["job"].(string)}, "completed")
			}
			f.reopen()
			v := f.p.z.panelPendingTrial()
			if v["id"] != id || v["phase"] != phase || v["slot"] != 1 {
				t.Fatalf("reopened %s: %v", phase, v)
			}
			runPanelPage(t, f.p, `
 const phase="`+phase+`",id=selected.trial.id;
 await click($("review"));
 await click(find("继续原任务"));
 assert(!selected.pending&&!selected.notices&&!selected.trial,$("events").textContent);
 assert.match($("events").textContent,/主控.*算力站自检已完成/);
 assert.equal(calls("message").length,0);
 assert.equal(calls("assistant").length,phase==="start"?2:1);
 assert.equal(calls("compute").length,phase==="finish"?0:1);
 assert.equal(calls("wait").length,phase==="finish"?0:1);
 assert(calls("assistant").every(v=>v.body.id===id));
 assert(calls("dispatch-peek").every(v=>v.data.request===id&&v.data.to==="主控"));
`)
			f.reopen()
			if len(f.p.z.turns) != 0 || f.p.z.panelPendingTrial() != nil {
				t.Fatal("completed trial returned after reopen")
			}
		})
	}
}

func TestPanelTrialExclusions(t *testing.T) {
	f := newDownloadFixture(t)
	add := func(f *downloadFixture, id, body string) {
		f.send(dispatchMsg(id, body), "forward")
		ack := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
		f.send(zoneInput{Op: "ack", ID: ack["id"].(string)}, "ack")
	}
	add(f, "one", "请检查电脑状态")
	z := f.p.z
	if z.panelPendingTrial() == nil {
		t.Fatal("missing trial")
	}
	f.send(turnsRoster("另一位", "主控"), "roster")
	if v := z.panelPendingTrial(); v != nil {
		t.Fatal("changed primary", v)
	}
	f.send(turnsRoster("主控", "另一位"), "roster")
	if z.panelPendingTrial() == nil {
		t.Fatal("lost original turn")
	}
	other := newDownloadFixture(t)
	add(other, "ordinary", "请检查电脑状态，再说说天气")
	if v := other.p.z.panelPendingTrial(); v != nil {
		t.Fatal("ordinary text became a trial", v)
	}
	t0 := &zoneTurn{work: z.work, peer: "主控", inputs: []labFile{{Name: "清单.csv", Data: []byte("item,qty\nbox,6\n")}, {Name: "说明.txt", Data: []byte("Claude-Study demo\n")}}}
	if z.identifyPanelTrial(t0, "请把这两份材料打包 @data/transfer/in/清单.csv @data/transfer/in/说明.txt") != nil {
		t.Fatal("non-fixture content became a trial")
	}
}

func TestPanelTrialStaleDialog(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	runPanelPage(t, f.p, `
 const m=await eventCall("message",{message:{id:"stale",title:"项目组(2)",side:"L",sender:"张三",text:"@助手 请检查电脑状态"}});
 await confirmSynthetic(await eventCall("dispatch-peek"),"项目组(2)");
 await refresh();
 await click($("review"));
 const old=find("继续原任务");
 const active=await eventCall("assistant",{id:m.id,assistant:{}});
 assert(active.can_compute);
 await click(old);
 assert.match($("notice").textContent,/变化/);
 assert(!calls("compute").length&&calls("assistant").length===1);
 assert.equal(selected.trial.phase,"compute");
 await click($("review"));
 await click(find("继续原任务"));
 assert.equal(calls("compute").length,1);
 assert.equal(calls("wait").length,1);
 assert(!selected.pending&&!selected.notices&&!selected.trial);
`)
}
