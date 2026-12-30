package main

import (
	"bytes"
	"net/url"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

func returnedMember(f *collectionFlow, destination string) (string, string) {
	f.t.Helper()
	sent, _, dir := assistantFolderUnpack(f, "codex", "明细 37")
	get := pcObservation(sent, "get", dir+"/子目录/汇总.txt", pcOutDir+destination)
	r := f.send(get, "pc-get")
	name := r["name"].(string)
	if !strings.Contains(r["stdout"].(string), pcOutDir+name) {
		f.t.Fatal("local path does not match transfer", r)
	}
	return get.ID, name
}

func TestReturnedMentionLocalName(t *testing.T) {
	for _, dest := range []string{"", "交付件.txt"} {
		t.Run("dest="+dest, func(t *testing.T) {
			f := completedFlow(t, false)
			f.send(directoryOp("poll"), "workspace-output")
			id, name := returnedMember(f, dest)
			if dest == "" && name != "汇总.txt" || dest != "" && name != dest {
				t.Fatal("wrong local destination", name)
			}
			f.restart()
			f.send(assistCommand(id, "请看 "+pcOutDir+name), "assistant")
			f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
			peek := zoneInput{Op: "dispatch-peek"}
			n := f.send(peek, "outbox")
			item := n["file"].(wxbridge.FileDecision)
			if n["to"] != "主控" || item.Name != name || item.Status != "offered" {
				t.Fatal("unexpected offer", n)
			}
			f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
			f.restart()
			f.reject(peek)
			claim := f.send(dispatchMsg("claim", "/取 "+name), "reply")
			file, ok := claim["attachment"].(*labFile)
			if !ok || file.Name != name || !bytes.Equal(file.Data, []byte("明细 37")) {
				t.Fatal("wrong private result", claim)
			}
		})
	}
}

func returnedNext(f *collectionFlow, action, peer string) row {
	f.t.Helper()
	n := f.send(zoneInput{Op: "dispatch-peek"}, action)
	if n["to"] != peer {
		f.t.Fatal("wrong recipient", n)
	}
	f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	return n
}

func TestReturnedMentionBatch(t *testing.T) {
	f := completedFlow(t, true)
	f.send(directoryOp("poll"), "workspace-output")
	names := []string{"文档.txt", "b.txt", "c.txt", "a.txt"}
	content := []string{"一", "二", "三", "四"}
	sent, paths := multiGetSource(f, "claude", names, content)
	get := multiGetInput(sent, paths...)
	f.send(get, "pc-get")
	// Local mentions exceed the independent directory cap. They must not
	// consume its missing-name budget or produce a second batch.
	text := "结果 " + pcOutDir + url.PathEscape(names[0]) + " " + pcOutDir + "b.txt " + pcOutDir + "c.txt " + pcOutDir + "a.txt " + pcOutDir + "b.txt " + pcOutDir + "缺件.txt"
	checkCollected(t, tickCollected(f, 0, observedTurn(sent, "answer", text)), sent, "completed", "wait", "after")
	if !f.z.history.Events[len(f.z.history.Events)-1].ReturnedNames {
		t.Fatal("collect did not record the new plan")
	}
	f.restart()
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	for i, name := range names {
		action := "notice"
		if i == 0 {
			action = "outbox"
		}
		n := returnedNext(f, action, "主控")
		file, ok := n["attachment"].(*labFile)
		if !ok || file.Name != name || string(file.Data) != content[i] {
			t.Fatal("changed selection order", n)
		}
		if i == 0 {
			miss := returnedNext(f, "notice", "主控")
			d := miss["file"].(wxbridge.FileDecision)
			if d.Reason != "not-found" || d.Name != "缺件.txt" || miss["attachment"] != nil {
				t.Fatal("expected one real miss", miss)
			}
			f.restart()
		}
	}
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestReturnedMentionIndependentFile(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"outAuto":true}`, "")
	f.send(directoryOp("poll"), "workspace-output")
	id, name := returnedMember(f, "新的.txt")
	f.send(directoryPut("另件.txt", "工作区"), "workspace-output")
	f.send(assistCommand(id, "结果 "+pcOutDir+name+" "+pcOutDir+"汇总.txt "+pcOutDir+"另件.txt"), "assistant")
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	own := returnedNext(f, "outbox", "主控")
	if file := own["attachment"].(*labFile); file.Name != name || string(file.Data) != "明细 37" {
		t.Fatal(own)
	}
	extra := returnedNext(f, "notice", "主控")
	if file := extra["attachment"].(*labFile); file.Name != "另件.txt" || string(file.Data) != "工作区" {
		t.Fatal(extra)
	}
	// The source basename was not the destination of this renamed get.
	d := returnedNext(f, "notice", "主控")["file"].(wxbridge.FileDecision)
	if d.Name != "汇总.txt" || d.Reason != "not-found" {
		t.Fatal("source was treated as another local copy", d)
	}
	f.restart()
	scanOutputs(f, 2)
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestReturnedMentionPrivateOffer(t *testing.T) {
	f := deferredFlow(t)
	f.send(directoryOp("poll"), "workspace-output")
	d := deferredZIP(f, "claude", "样本.txt", "本回合")
	const name = "改名.zip"
	expected := d.download(f, name)
	// Carry the downloaded but unanswered turn through both ordinary
	// directory formats. The assistant must still match the local name.
	g, err := handoffGuardImport(t, turnsSnapshot(f))
	if err != nil {
		t.Fatal(err)
	}
	f = hostCycle(t, g, false)
	fresh := importedHandoff(f)
	if f.z.outputs == nil || len(f.z.slots) != 0 {
		t.Fatal("missing output baseline or recreated station")
	}
	f.send(assistCommand(fresh["id"].(string), "已生成 "+pcOutDir+name), "assistant")
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	delivered := returnedNext(f, "outbox", "主控")
	if delivered["file"].(wxbridge.FileDecision).Name != name {
		t.Fatal(delivered)
	}
	f.restart()
	peek := zoneInput{Op: "dispatch-peek"}
	f.reject(peek)
	for i, peer := range []string{"主控", "乙方"} {
		msg := dispatchMsg("refer-"+peer, "@codex 再核对")
		msg.Message.Title = peer
		id := f.send(msg, "forward")["id"].(string)
		f.send(zoneInput{Op: "act", ID: id, Answer: "请看 " + pcOutDir + name}, "completed")
		if f.z.history.Events[len(f.z.history.Events)-1].ReturnedNames != (i == 0) {
			t.Fatal("a private offer changed another peer's answer")
		}
		returnedNext(f, "outbox", peer)
		if i == 1 {
			x := returnedNext(f, "notice", peer)
			if x["attachment"] != nil || x["file"].(wxbridge.FileDecision).Reason != "not-found" {
				t.Fatal("disclosed a private file", x)
			}
			q := dispatchMsg("other-claim", "/取 "+name)
			q.Message.Title = peer
			denied := f.send(q, "reply")
			if denied["attachment"] != nil {
				t.Fatal("cross-peer claim")
			}
			confirmTextReply(f, denied)
		}
		f.reject(peek)
	}
	f.restart()
	claim := f.send(dispatchMsg("owner", "/取 "+name), "reply")
	if file := claim["attachment"].(*labFile); !bytes.Equal(file.Data, expected) {
		t.Fatal("wrong bytes")
	}
	if again := f.send(dispatchMsg("repeat", "/取 "+name), "reply"); again["attachment"] != nil {
		t.Fatal("repeated claim")
	}
}

func TestReturnedMentionHistory(t *testing.T) {
	f := completedFlow(t, false)
	f.send(directoryOp("poll"), "workspace-output")
	id, name := returnedMember(f, "历史.txt")
	f.z.legacyMentions = true
	f.send(assistCommand(id, "请看 "+pcOutDir+name), "assistant")
	snapshot := func() []byte { return f.send(zoneInput{Op: "checkpoint"}, "checkpoint")["snapshot"].([]byte) }
	before := snapshot()
	f.restart()
	if f.z.legacyMentions || !bytes.Equal(before, snapshot()) || bytes.Contains(before, []byte("ReturnedNames")) {
		t.Fatal("legacy receipt was rewritten or leaked into new events")
	}
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	returnedNext(f, "outbox", "主控")
	if n := returnedNext(f, "notice", "主控"); n["file"].(wxbridge.FileDecision).Reason != "not-found" {
		t.Fatal("legacy missing-file notice changed", n)
	}
	next := f.send(dispatchMsg("new", "@codex 再确认"), "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: next, Answer: "查看 " + pcOutDir + name}, "completed")
	if bytes.Count(snapshot(), []byte("ReturnedNames")) != 1 {
		t.Fatal("new reply requires its own history marker")
	}
	f.restart()
	returnedNext(f, "outbox", "主控")
	f.reject(zoneInput{Op: "dispatch-peek"})
	f.z.history.Events[0].ReturnedNames = true
	if restored, err := restoreZones(t.Context(), snapshot()); err == nil {
		restored.close()
		t.Fatal("accepted an unrelated marker")
	}
}

func TestReturnedMentionLimits(t *testing.T) {
	names := []string{"a.txt", "b.txt", "c.txt", "d.txt"}
	handled := []string{"甲.txt", "乙.txt", "a.txt.txt"}
	all := append(slices.Clone(handled), names...)
	text := pcOutDir + strings.Join(all, " "+pcOutDir)
	plan, many := wxbridge.PlanDirectoryMentions("主控", text, names, handled)
	if !slices.Equal(many, names) || len(plan) != 1 || plan[0].Reason != "many" || !slices.Equal(plan[0].Choices, names) {
		t.Fatal(plan, many)
	}
	// A longer local name must not accidentally trigger a prefix download.
	plan, many = wxbridge.PlanDirectoryMentions("主控", pcOutDir+"a.txt.txt", names, handled)
	if len(plan) != 0 || len(many) != 0 {
		t.Fatal(plan, many)
	}
}

func TestReturnedMentionLifetime(t *testing.T) {
	f := completedFlow(t, false)
	f.send(directoryOp("poll"), "workspace-output")
	id, name := returnedMember(f, "限时.txt")
	reference := "结果 " + pcOutDir + name
	f.send(assistCommand(id, reference), "assistant")
	f.inFlush(3)
	returnedNext(f, "outbox", "主控")
	peek := zoneInput{Op: "dispatch-peek"}
	f.reject(peek)
	group := f.send(inflightGroupInput(), "forward")
	f.send(zoneInput{Op: "act", ID: group["id"].(string), Answer: reference}, "completed")
	if r := returnedNext(f, "outbox", "项目组"); r["attachment"] != nil || r["file"] != nil {
		t.Fatal("a group inherited a private offer")
	}
	f.reject(peek)
	for range 23 {
		f.inFlush(3600)
	}
	f.inFlush(3599)
	for i, key := range []string{"before", "expired"} {
		if i > 0 {
			f.inFlush(1)
		}
		r := f.send(dispatchMsg(key, "@codex 核对"+key), "forward")
		f.send(zoneInput{Op: "act", ID: r["id"].(string), Answer: reference}, "completed")
		returnedNext(f, "outbox", "主控")
		if i == 1 {
			miss := returnedNext(f, "notice", "主控")["file"].(wxbridge.FileDecision)
			if miss.Reason != "not-found" || miss.Name != name {
				t.Fatal("an expired offer hid a real miss", miss)
			}
		}
		f.reject(peek)
	}
	f.restart()
	if x := f.send(dispatchMsg("expired-claim", "/取 "+name), "reply"); x["attachment"] != nil {
		t.Fatal("an additional mention renewed the offer")
	}
}
