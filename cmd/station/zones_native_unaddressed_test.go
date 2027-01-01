package main

import (
	"bytes"
	"maps"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

func unaddressedTree(roster zoneInput, entries string) wxbridge.BridgeTree {
	return wxbridge.BridgeTree{nativeControl: roster.Roster, completedSendq: []byte(entries)}
}

const unaddressedRows = `[{"id":"old","text":"未写收件人"},{"id":"valid","text":"发给乙方","to":"乙方"}]`

func unaddressedNext(f *collectionFlow, peer, text string) zoneInput {
	f.t.Helper()
	item := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if item["to"] != peer || !slices.Equal(item["parts"].([]string), []string{text}) {
		f.t.Fatal(item)
	}
	return zoneInput{Op: "ack", ID: item["id"].(string)}
}

func TestNativeUnaddressedContinue(t *testing.T) {
	groups := zoneInput{Roster: nativeJSON(row{"contacts": []row{{"name": "主控"}}, "groups": []row{
		{"name": "甲群", "members": []string{"张三"}, "self": "助手", "agent": "codex"},
		{"name": "乙群", "members": []string{"李四"}, "self": "助手", "agent": "codex"},
	}})}
	for _, tc := range []struct {
		label            string
		roster           zoneInput
		rows, peer, text string
	}{
		{"private", zoneInput{Roster: []byte(`{"contacts":[{"name":"主控"},{"name":"乙方"}]}`)}, unaddressedRows, "乙方", "发给乙方"},
		{"mixed", controlRoster("主控", "张三"), `[{"id":"old","text":"张三：不推断群"},{"id":"valid","text":"张三：新消息","to":"项目组"}]`, "项目组", "张三：新消息"},
		{"groups", groups, `[{"id":"old","text":"未写收件人","to":null},{"id":"valid","to":"乙群","text":"李四：新消息"}]`, "乙群", "李四：新消息"},
		{"reordered", turnsRoster("乙方", "主控"), `[{"id":"old","kind":"answer","target":"codex","text":"未写收件人"},{"id":"valid","to":"主控","text":"已指定"}]`, "主控", "已指定"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			tree := unaddressedTree(tc.roster, tc.rows)
			f := nativeStoreFlow(t, nativeFresh(t, tree))
			f.restart()
			if f.z.sendCount() != 1 || len(f.z.queue.Pending()) != 0 {
				t.Fatal("wrong active queues")
			}
			clean := turnsSnapshot(f)
			items, e := nativeList[nativeReply](clean[completedSendq], 256)
			if e != nil || len(items) != 1 || items[0].ID != "valid" || items[0].To != tc.peer || items[0].Text != tc.text {
				t.Fatal(items, e)
			}
			for _, g := range []*collectionFlow{f, nativeStoreFlow(t, nativeFresh(t, clean)), hostCycle(t, f, false)} {
				ack := unaddressedNext(g, tc.peer, tc.text)
				g.send(ack, "ack")
				g.restart()
				g.reject(ack)
				g.reject(zoneInput{Op: "dispatch-peek"})
			}
		})
	}
}

func TestNativeUnaddressedSingleContact(t *testing.T) {
	tree := unaddressedTree(controlRoster("唯一联系人"), `[{"id":"a","text":"第一条"},{"id":"b","text":"第二条","to":null}]`)
	f := nativeStoreFlow(t, nativeFresh(t, tree))
	rows, e := nativeList[nativeReply](turnsSnapshot(f)[completedSendq], 256)
	if e != nil || len(rows) != 2 || rows[0].To != "唯一联系人" || rows[1].To != "唯一联系人" {
		t.Fatal(rows, e)
	}
	f.send(unaddressedNext(f, "唯一联系人", "第一条"), "ack")
	f.restart()
	pending := unaddressedNext(f, "唯一联系人", "第二条")
	f.send(controlRoster("新联系人"), "roster")
	f.restart()
	f.reject(pending)
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestNativeUnaddressedBareHost(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	tree, e := f.z.hostFiles(false)
	if e != nil {
		t.Fatal(e)
	}
	delete(tree, wxbridge.HostIndexFile)
	delete(tree, hostRouteIndex("ws02"))
	c, _ := f.z.manager.Get("ws02")
	tree[hostHome(c)+completedSendq] = []byte(unaddressedRows)
	z, e := readHostSnapshot(t.Context(), tree)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(z.close)
	g := &collectionFlow{t, z}
	g.restart()
	for _, h := range []*collectionFlow{hostCycle(t, g, false), hostCycle(t, g, true)} {
		ack := unaddressedNext(h, "乙方", "发给乙方")
		h.send(ack, "ack")
		h.reject(zoneInput{Op: "dispatch-peek"})
	}
}

func TestNativeUnaddressedGroupOnly(t *testing.T) {
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "roster", Roster: []byte(`{"contacts":[{"name":"主控"}],"groups":[{"name":"甲群","self":"助手","members":["张三"],"agent":"codex"},{"name":"乙群","self":"助手","members":["李四"],"agent":"codex"}]}`)}, "roster")
	tree, err := f.z.hostFiles(false)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := f.z.manager.Get("ws02")
	// Use only the host records and the original sendq. Let the host
	// rebuild the control directory from its group-only feature profile.
	for name := range tree {
		if strings.HasPrefix(name, hostControl("ws02")) || strings.HasPrefix(name, hostHome(c)+nativeRoot) {
			delete(tree, name)
		}
	}
	delete(tree, wxbridge.HostIndexFile)
	delete(tree, hostRouteIndex("ws02"))
	tree[wxbridge.HostLimitsFile] = []byte("COMM=group\nCOMPUTE=task\nCOMPUTE_STATIONS=3\n")
	tree[hostHome(c)+completedSendq] = []byte(`[{"id":"old","text":"未写收件人"},{"id":"ok","text":"李四：群回复","to":"乙群"}]`)
	z, err := readHostSnapshot(t.Context(), tree)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(z.close)
	if z.wechat.PrimaryContact() != "" || z.sendCount() != 1 {
		t.Fatal("expected groups only")
	}
	g := &collectionFlow{t, z}
	g.restart()
	g.send(unaddressedNext(g, "乙群", "李四：群回复"), "ack")
	g.reject(zoneInput{Op: "dispatch-peek"})
	// A disabled channel is still in the host's roster. Do not silently
	// discard its pending message as if the contact had been deleted.
	tree[hostHome(c)+nativeRoot+"peers.json"] = []byte(`{"slots":{"主控":1},"next":2}`)
	tree[hostHome(c)+completedSendq] = []byte(`[{"id":"old","text":"私聊暂时关闭","to":"主控"}]`)
	if disabled, err := readHostSnapshot(t.Context(), tree); err == nil {
		disabled.close()
		t.Fatal("discarded hidden active contact")
	}
}

func TestNativeUnaddressedInvalid(t *testing.T) {
	check := func(tree wxbridge.BridgeTree) {
		t.Helper()
		f := collectionStart(t, false)
		if err := f.z.loadBridgeSeed(&bridgeSeed{Files: tree}); err == nil {
			t.Fatalf("accepted %s", tree[completedSendq])
		}
	}
	check(unaddressedTree(controlRoster("主控"), `[{"id":"old","text":"空串非空值","to":""}]`))
	check(unaddressedTree(zoneInput{Roster: []byte(`{"groups":[{"name":"甲群","self":"助手","members":["张三"],"agent":"codex"}]}`)}, `[{"id":"old","text":"张三：无收件人"}]`))
	for _, rows := range []string{
		`[{"id":"old","text":"无效","to":"已撤销"}]`,
		`[{"id":"old","text":"不在名单：无效","to":"项目组"}]`,
		`[{"id":"old","text":"重复"},{"id":"old","text":"重复","to":"主控"}]`,
		`[{"id":"old","text":"无效","kind":"output"}]`,
		`[{"id":"old","text":"无效","kind":"mystery"}]`,
		`[{"id":"old","text":"无效","kind":"answer","target":"../bad"}]`,
		`[{"id":"old","text":"无效","kind":"ack","times":{"seen":-42}}]`,
		`[{"id":"old","text":"   "}]`,
	} {
		check(unaddressedTree(controlRoster("主控", "张三"), rows))
	}
	for _, roster := range []zoneInput{controlRoster("主控"), controlRoster("主控", "张三")} {
		cp := unaddressedTree(roster, `[{"id":"old","text":"已重算摘要"}]`)
		newNativeIndex(collectionStart(t, false).z.now).seal(cp)
		check(cp)
	}
	stage := startNativeStage(t)
	tree := turnsSnapshot(stage)
	rows, e := nativeList[nativeReply](tree[completedSendq], 256)
	if e != nil || len(rows) != 1 || rows[0].Kind != "file" {
		t.Fatal(e, rows)
	}
	cp := maps.Clone(tree)
	delete(cp, "snapshot.json")
	rows[0].To = ""
	cp[completedSendq] = nativeJSON(rows)
	reject := collectionStart(t, false)
	reject.z.now = stage.z.now
	if err := reject.z.loadBridgeSeed(&bridgeSeed{Files: cp}); err == nil {
		t.Fatal("unaddressed staged data")
	}
}

func TestNativeUnaddressedLegacyReplay(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		seed := &bridgeSeed{Files: unaddressedTree(turnsRoster("主控", "乙方"), unaddressedRows)}
		f := collectionStart(t, false)
		f.z.legacyV22, f.z.legacyV23, f.z.legacyV24 = true, true, true
		f.z.history.QueueClock = true
		f.z.history.SeedRevision = 22
		f.z.history.Bridge = seed
		if err := f.z.loadBridgeSeed(seed); err != nil {
			t.Fatal(err)
		}
		old := unaddressedNext(f, "主控", "未写收件人")
		if confirmed {
			f.send(old, "ack")
		}
		for i := range f.z.history.Events {
			f.z.history.Events[i].Revision = 22
		}
		before := nativeJSON(f.z.history)
		f.restart()
		if !bytes.Equal(before, nativeJSON(f.z.history)) || f.z.sendCount() != 1 {
			t.Fatal("v22 replay changed the history or left an ambiguous delivery")
		}
		f.reject(old)
		ack := unaddressedNext(f, "乙方", "发给乙方")
		if ack.ID == old.ID {
			t.Fatal("stale receipt could acknowledge following item")
		}
		f.restart()
		if unaddressedNext(f, "乙方", "发给乙方").ID != ack.ID {
			t.Fatal("mixed replay changed the addressed receipt")
		}
		f.send(ack, "ack")
		f.restart()
		f.reject(zoneInput{Op: "dispatch-peek"})
	}
}

func retiredReplyTree() wxbridge.BridgeTree {
	tree := unaddressedTree(turnsRoster("现主控", "乙方"), `[
		{"id":"old","to":"旧主控","text":"不应发给现主控","kind":"ack","target":"codex"},
		{"id":"b","to":"乙方","text":"乙方的消息"},
		{"id":"group","to":"旧群","text":"甲：群里的消息","target":"codex"},
		{"id":"a","to":"现主控","text":"现主控的消息"}
	]`)
	tree[nativeRoot+"peers.json"] = []byte(`{"slots":{"旧主控":1,"现主控":2,"乙方":3},"next":4}`)
	tree[nativeRoot+"group-slots.json"] = []byte(`{"slots":{"旧群":1},"next":2}`)
	return tree
}

func TestNativeUnaddressedRetiredRecipients(t *testing.T) {
	f := nativeStoreFlow(t, nativeFresh(t, retiredReplyTree()))
	f.restart()
	if f.z.sendCount() != 2 || f.z.deliveryDelay() != 0 || !slices.Contains(f.z.delivery.problems, "send-dropped") {
		t.Fatal("retired recipients were attempted or not reported", f.z.delivery.problems)
	}
	clean := turnsSnapshot(f)
	items, err := nativeList[nativeReply](clean[completedSendq], 256)
	if err != nil || len(items) != 2 || items[0].ID != "b" || items[1].ID != "a" ||
		bytes.Contains(clean[completedSendq], []byte("旧主控")) || bytes.Contains(clean[completedSendq], []byte("旧群")) {
		t.Fatal("lost order or kept retired text", items, err)
	}
	for _, g := range []*collectionFlow{nativeStoreFlow(t, nativeFresh(t, clean)), hostCycle(t, f, false), hostCycle(t, f, true), f} {
		first := unaddressedNext(g, "乙方", "乙方的消息")
		g.send(first, "ack")
		g.restart()
		g.reject(first)
		g.send(unaddressedNext(g, "现主控", "现主控的消息"), "ack")
		g.send(turnsRoster("现主控", "旧主控", "乙方"), "roster")
		g.restart()
		g.reject(zoneInput{Op: "dispatch-peek"})
	}
}

func TestNativeUnaddressedOnlySurvivor(t *testing.T) {
	tree := unaddressedTree(controlRoster("乙方"), `[{"id":"retired","to":"已删除","text":"原收件人已移除"},{"id":"current","to":"乙方","text":"乙方的消息"}]`)
	tree[nativeRoot+"peers.json"] = []byte(`{"slots":{"已删除":1,"乙方":2},"next":3}`)
	f := nativeStoreFlow(t, nativeFresh(t, tree))
	f.restart()
	if f.z.sendCount() != 1 || !slices.Equal(f.z.delivery.problems, []string{"send-dropped"}) {
		t.Fatal("old recipient leaked to sole contact")
	}
	f.send(unaddressedNext(f, "乙方", "乙方的消息"), "ack")
	f.restart()
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestNativeUnaddressedDropNoticeRevision(t *testing.T) {
	for _, rev := range []uint8{35, 36} {
		tree := unaddressedTree(turnsRoster("甲方", "乙方"), unaddressedRows)
		h := &zoneHistory{Version: 1, Epoch: collectionStart(t, false).z.now, SeedRevision: rev, QueueClock: true, Bridge: &bridgeSeed{Files: tree}}
		f, err := replayConnectionHistory(t, h)
		if err != nil {
			t.Fatal(err)
		}
		f.restart()
		if f.z.sendCount() != 1 || f.z.deliveryDelay() != 0 || slices.Contains(f.z.delivery.problems, "send-dropped") != (rev >= 36) {
			t.Fatal("changed unaddressed text history", rev, f.z.delivery.problems)
		}
		f.send(unaddressedNext(f, "乙方", "发给乙方"), "ack")
	}
}

func TestNativeUnaddressedRetiredChecks(t *testing.T) {
	for _, tc := range []struct{ label, entry string }{
		{"unknown", `{"id":"old","to":"旧主控2","text":"不曾出现"}`},
		{"malformed", `{"id":"old","to":"旧主控","text":" "}`},
		{"duplicate", `{"id":"old","to":"旧主控","text":"已撤销"},{"id":"old","to":"现主控","text":"重复"}`},
		{"file", `{"id":"old","to":"旧主控","text":"文件","kind":"file"}`},
		{"output", `{"id":"old","to":"旧主控","text":"待领取","kind":"output"}`},
		{"media", `{"id":"old","to":"旧主控","text":"文件","media":"file"}`},
		{"bad-target", `{"id":"old","to":"旧群","text":"答复","target":"../other"}`},
		{"bad-time", `{"id":"old","to":"旧主控","text":"确认","kind":"ack","times":{"queued":-30}}`},
		{"bad-kind", `{"id":"old","to":"旧主控","text":"未知类型","kind":"other"}`},
		{"ambiguous", ""}, {"reused-group-name", ""}, {"unknown-slot", ""}, {"indexed", ""}, {"v35", ""},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := collectionStart(t, false)
			tree := retiredReplyTree()
			switch tc.label {
			case "ambiguous":
				tree[nativeRoot+"group-slots.json"] = []byte(`{"slots":{"旧主控":2,"旧群":1},"next":3}`)
			case "reused-group-name":
				// The group was removed. A new private contact now has its
				// exact label. A raw sendq row doesn't state which it meant.
				tree[nativeControl] = turnsRoster("现主控", "乙方", "旧群").Roster
			case "unknown-slot":
				delete(tree, nativeRoot+"peers.json")
			case "indexed":
				newNativeIndex(f.z.now).seal(tree)
			case "v35":
				h := &zoneHistory{Version: 1, Epoch: f.z.now, SeedRevision: 35, QueueClock: true, Bridge: &bridgeSeed{Files: tree}}
				if _, err := replayConnectionHistory(t, h); err == nil {
					t.Fatal("v35 accepted a removed recipient")
				}
				return
			default:
				tree[completedSendq] = []byte("[" + tc.entry + "]")
			}
			if err := f.z.loadBridgeSeed(&bridgeSeed{Files: tree}); err == nil {
				t.Fatal("accepted unproved or non-text removal")
			}
		})
	}
}
