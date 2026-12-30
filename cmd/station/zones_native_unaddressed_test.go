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
