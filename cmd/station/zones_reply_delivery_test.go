package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

func commandPeer(id, to, text string) zoneInput {
	q := assistMessage(id, text)
	q.Message.Title = to
	return q
}

func TestReplyDeliveryPlainText(t *testing.T) {
	f := collectionStart(t, false)
	var expected []row
	for i, cmd := range []string{"/帮助", "/新", "/列表", "/状态", "/停", "/模型", "/桥", "/文件", "/继续", "/状态 项目组", "/停 项目组", "/未知", "@codex"} {
		q := assistMessage(fmt.Sprint(i), cmd)
		r := f.send(q, "reply")
		f.send(q, "drop")
		if r["to"] != "主控" || r["id"] != nil || r["text"] == nil {
			t.Fatal(r)
		}
		if cmd == "/桥" && !strings.Contains(r["text"].(string), "待发回 6 条") {
			t.Fatal("summary counted itself", r)
		}
		expected = append(expected, r)
	}
	if f.z.sendCount() != len(expected) || len(f.z.turns) != 0 {
		t.Fatal("unexpected work")
	}
	f.restart()
	for _, r := range expected {
		id := confirmTextReply(f, r)
		f.reject(zoneInput{Op: "ack", ID: id})
	}
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestReplyDeliveryCapacity(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	f.send(confirmGroupInput("ocr", "等确认"), "reply")
	for i := range 256 {
		f.send(commandPeer(fmt.Sprint(i), "乙方", "/状态"), "reply")
	}
	d := &f.z.dispatch
	if len(d.notes) != 256 || d.sequence != 256 || d.notes[0].kind != "confirm-prompt" {
		t.Fatal("command displaced a pending confirmation")
	}
	second := d.notes[1].id
	f.send(commandPeer("work", "乙方", "开始工作"), "forward")
	f.restart()
	d = &f.z.dispatch
	if len(d.notes) != 256 || d.notes[1].id == second || d.notes[255].kind != "ack" {
		t.Fatal("task receipt did not replace the earliest ordinary reply")
	}
	confirmHead(f, "confirm-prompt", "主控", "等确认")
}

func fullSavedAnswers(kind string) (wxbridge.BridgeTree, []nativeReply) {
	rows := make([]nativeReply, 256)
	for i := range rows {
		rows[i] = nativeReply{ID: fmt.Sprintf("saved-%d", i), To: "主控", Target: "claude", Kind: kind, Text: fmt.Sprintf("[claude] 已存答复 %d", i)}
	}
	for i := range 3 {
		rows[i].Text = fmt.Sprintf("[claude %d/3] 旧答复", i+1)
	}
	tree := wxbridge.BridgeTree{nativeControl: turnsRoster("主控", "乙方").Roster, completedSendq: nativeJSON(rows)}
	return tree, rows
}

func TestReplyDeliveryNativeSegmentsAtCapacity(t *testing.T) {
	for _, kind := range []string{"", "answer"} {
		tree, rows := fullSavedAnswers(kind)
		f := nativeStoreFlow(t, nativeFresh(t, tree))
		f.send(commandPeer("more-work", "乙方", "核对新任务"), "forward")
		f.restart()
		if len(f.z.queue.Pending()) != 1 || len(f.z.dispatch.notes) != len(rows) {
			t.Fatal("lost pending work")
		}
		for i, n := range f.z.dispatch.notes {
			if n.nativeID != rows[i].ID || n.text != rows[i].Text || n.to != rows[i].To {
				t.Fatalf("new receipt displaced saved answer %q at row %d", kind, i)
			}
		}
		// A missed early acknowledgment must not be serialized as sent.
		// A later acceptance may add exactly one after a space opens up.
		g := nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))
		task := g.z.queue.Pending()[0]
		if d := g.z.turns[task.ID].dispatch; d.early || d.marks.Early {
			t.Fatal("recorded an acknowledgment that never fit")
		}
		g.send(unaddressedNext(g, "主控", rows[0].Text), "ack")
		if sent := tickSent(g); sent["id"] != task.ID {
			t.Fatal(sent)
		}
		g.restart()
		if more := tickCollected(g, 0); len(more) != 0 {
			t.Fatal("duplicate submission", more)
		}
		notes := g.z.dispatch.notes
		if len(notes) != len(rows) || notes[0].nativeID != rows[1].ID || notes[255].kind != "ack" ||
			notes[255].request != task.ID || notes[255].to != "乙方" || notes[255].marks.Early {
			t.Fatal("did not preserve the suffix and append the later acknowledgment")
		}
	}
}

func TestReplyDeliveryNativeCapacityV35(t *testing.T) {
	tree, rows := fullSavedAnswers("answer")
	f := collectionStart(t, false)
	seed := &bridgeSeed{Files: tree}
	f.z.legacyV35 = true
	f.z.history.QueueClock = true
	f.z.history.SeedRevision, f.z.history.Bridge = 35, seed
	if err := f.z.loadBridgeSeed(seed); err != nil {
		t.Fatal(err)
	}
	f.send(commandPeer("legacy-work", "乙方", "核对旧任务"), "forward")
	f.z.history.Events[0].Revision = 35
	f.restart()
	notes := f.z.dispatch.notes
	if len(notes) != len(rows) || notes[0].nativeID != rows[1].ID || notes[255].kind != "ack" || f.z.legacyV35 {
		t.Fatal("changed the old queue or leaked the old policy")
	}
}

func TestReplyDeliveryImportReceipt(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	first := f.send(commandPeer("one", "主控", "/状态"), "reply")
	next := f.send(commandPeer("two", "乙方", "/状态"), "reply")
	stale := confirmTextReply(f, first)
	g := nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))
	peek := zoneInput{Op: "dispatch-peek"}
	head := g.send(peek, "notice")
	if head["id"] == stale || head["to"] != "乙方" {
		t.Fatal(head)
	}
	g.reject(zoneInput{Op: "ack", ID: stale})
	g.reject(zoneInput{Op: "drain", ID: stale, Mode: "error"})
	g.restart()
	if confirmTextReply(g, next) != head["id"] {
		t.Fatal("replay changed the receipt")
	}
	g.reject(peek)
}

func TestReplyDeliveryGroupAccess(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	f.send(inflightGroupInput(), "forward")
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["to"] != "项目组" || n["kind"] != "ack" {
		t.Fatal(n)
	}
	f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	q := commandPeer("query", "乙方", "/状态 项目组")
	status := f.send(q, "reply")
	if status["pending"] != 1 || status["to"] != "乙方" || status["peer"] != "项目组" {
		t.Fatal(status)
	}
	f.send(commandPeer("unknown", "陌生人", "/停 项目组"), "drop")
	if len(f.z.turns) != 1 {
		t.Fatal("unknown sender stopped a task")
	}
	private := f.send(assistMessage("own", "单独的任务"), "forward")
	stop := f.send(commandPeer("stop", "乙方", "/停 项目组"), "reply")
	if stop["discarded"] != 1 || stop["to"] != "乙方" || len(f.z.turns) != 1 || f.z.turns[private["id"].(string)] == nil {
		t.Fatal(stop)
	}
	for _, g := range []*collectionFlow{f, hostCycle(t, f, true), nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))} {
		g.restart()
		confirmTextReply(g, status)
		ack := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
		if ack["to"] != "主控" || ack["kind"] != "ack" {
			t.Fatal(ack)
		}
		g.send(zoneInput{Op: "ack", ID: ack["id"].(string)}, "ack")
		confirmTextReply(g, stop)
		g.reject(zoneInput{Op: "dispatch-peek"})
	}
}

func TestReplyDeliveryGroupGuard(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	q := commandPeer("query", "乙方", "/状态 项目组")
	r := f.z.wechat.HandleSelected(f.z.now, *q.Message)
	if !f.z.mayQueryGroup(r) {
		t.Fatal("local private status not recognized")
	}
	f.z.cli = &zoneCLI{}
	remote := f.z.mayQueryGroup(r)
	f.z.cli = nil
	if remote {
		t.Fatal("secondary contact acquired external terminal access")
	}
	for _, bad := range []string{"thread", "command", "group", "sender", "agent", "to"} {
		wrong := r
		switch bad {
		case "thread":
			wrong.Thread = "ext-codex"
		case "command":
			wrong.Command = "list"
		case "group":
			wrong.Arg = "其他群"
		case "sender":
			wrong.Sender = "张三"
		case "agent":
			wrong.Agent = "claude"
		case "to":
			wrong.ReplyTo = "陌生人"
		}
		if f.z.mayQueryGroup(wrong) {
			t.Fatal(bad)
		}
	}
}

func TestReplyDeliveryRosterWithdrawal(t *testing.T) {
	for _, changed := range []zoneInput{turnsRoster("主控"), controlRoster("乙方")} {
		f := collectionStart(t, false)
		f.send(turnsRoster("主控", "乙方"), "roster")
		f.send(commandPeer("q", "乙方", "/状态 项目组"), "reply")
		item := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
		f.send(changed, "roster")
		f.send(turnsRoster("主控", "乙方"), "roster")
		f.restart()
		f.reject(zoneInput{Op: "ack", ID: item["id"].(string)})
		f.reject(zoneInput{Op: "dispatch-peek"})
	}
}

func TestReplyDeliveryFilesAndOrder(t *testing.T) {
	f := collectionStart(t, false)
	before := f.send(assistMessage("before", "/取 素材.txt"), "reply")
	if !strings.Contains(before["text"].(string), "素材.txt") {
		t.Fatal(before)
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	denied := f.send(assistMessage("no", "/取 保密名字.txt"), "reply")
	checkUnconfiguredClaim(t, denied)
	f.send(assistMessage("hidden", "/文件"), "drop")
	f.restart()
	confirmTextReply(f, denied)
	f.reject(zoneInput{Op: "dispatch-peek"})
	f.send(zoneInput{Op: "file-link"}, "file-link")
	g := nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))
	confirmTextReply(g, before)
	g.reject(zoneInput{Op: "dispatch-peek"})
}

func TestReplyDeliveryRetryAndArchive(t *testing.T) {
	for _, kind := range []string{"private", "group", "admin", "ocr"} {
		t.Run(kind, func(t *testing.T) {
			f := collectionStart(t, false)
			f.send(turnsRoster("主控", "乙方"), "roster")
			q := assistMessage("cmd", "/帮助")
			if kind == "group" {
				q = commandPeer("cmd", "项目组(3)", "@助手 /状态")
				q.Message.Sender = "张三"
			}
			if kind == "admin" {
				q = assistMessage("cmd", "/状态 项目组")
			}
			if kind == "ocr" {
				q = confirmGroupInput("ocr", "附件核对")
			}
			r := f.send(q, "reply")
			n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
			wrong := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "乙方"})
			saved := zoneInput{Op: "unsent", ID: wrong.ID}
			expectDrain(f, wrong, "retry", false, 0)
			f.restart()
			f.reject(saved)
			expectDrain(f, wrong, "failed", true, 0)
			f.restart()
			archived := f.send(saved, "unsent")
			if archived["text"] != r["text"] || archived["to"] != r["to"] {
				t.Fatal(archived)
			}
			notice := deliveryIssue(f, "切不到这个对话")
			line := notice["parts"].([]string)[0]
			if strings.Contains(line, r["text"].(string)) || strings.HasPrefix(line, "[群「项目组」] ") != (kind == "group") {
				t.Fatal(line)
			}
			failed := deliveryObservation(notice, 0, wxbridge.ChatEvidence{Title: "乙方"})
			expectDrain(f, failed, "retry", false, 0)
			expectDrain(f, failed, "failed", true, 0)
			f.reject(zoneInput{Op: "dispatch-peek"})
			if unsent := f.send(zoneInput{Op: "delivery-status"}, "delivery-status")["unsent"]; unsent != 1 {
				t.Fatal(unsent)
			}
			update := controlRoster("乙方", "张三")
			if kind != "private" {
				update = controlRoster("主控")
			}
			f.send(update, "roster")
			f.restart()
			f.reject(saved)
		})
	}
}

func TestReplyDeliveryNativeIndex(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	r := f.send(assistMessage("s", "/状态 项目组"), "reply")
	tree := turnsSnapshot(f)
	for _, bad := range []string{"title", "slot", "subject", "self", "agent", "member", "to", "text", "extra", "overlap", "orphan", "downgrade"} {
		cp := maps.Clone(tree)
		m, err := readNativeIndex(cp)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := nativeList[nativeReply](cp[completedSendq], 256)
		if err != nil || len(rows) != 1 || len(m.Replies) != 1 {
			t.Fatal(rows, err)
		}
		item := &rows[0]
		id := item.ID
		c := m.Replies[id]
		if item.Kind != "" || item.Target != "" || item.To != "主控" || c.SubjectSlot != "g1" || c.Route.Subject != "项目组" || item.Text != r["text"] {
			t.Fatal(item, c)
		}
		switch bad {
		case "title":
			c.Route.Subject = "其他群"
		case "slot":
			c.Slot = "2"
		case "subject":
			c.SubjectSlot = "g9"
		case "self":
			c.Route.Self = "新人"
		case "agent":
			c.Route.Agent = "claude"
		case "member":
			c.Member = "张三"
		case "to":
			item.To = "乙方"
		case "text":
			item.Text += "改动"
		case "extra":
			item.Kind = "reply"
		case "overlap":
			m.Confirmations = map[string]nativeConfirmation{id: {}}
		case "orphan":
			id = "extra"
		}
		// Recompute both consistency digests for role changes. Scope
		// validation must stand even when the checksums were regenerated.
		if bad != "text" {
			c.SHA256 = c.digest(*item)
		}
		m.Replies[id] = c
		cp[completedSendq] = nativeJSON(rows)
		delete(cp, "snapshot.json")
		m.seal(cp)
		g := collectionStart(t, false)
		g.z.legacyV24 = bad == "downgrade"
		if g.z.loadBridgeSeed(&bridgeSeed{Files: cp}) == nil {
			t.Fatal("invalid index accepted", bad)
		}
	}
	bare := maps.Clone(tree)
	delete(bare, "snapshot.json")
	g := nativeStoreFlow(t, nativeFresh(t, bare))
	n := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["kind"] != "notice" || n["to"] != "主控" || !slices.Equal(n["parts"].([]string), []string{r["text"].(string)}) || len(g.z.turns) != 0 {
		t.Fatal(n)
	}
}

func TestReplyDeliveryFaultAndPause(t *testing.T) {
	f := collectionStart(t, false)
	rows := []row{}
	for i, v := range []struct{ cmd, mode string }{
		{"/列表", "probe-failed"}, {"/停", "interrupt-failed"}, {"/模型 unit high", "close-failed"},
	} {
		q := assistMessage(fmt.Sprint(i), v.cmd)
		q.Mode = v.mode
		rows = append(rows, f.send(q, "reply"))
	}
	f.send(assistMessage("manual", "/暂停"), "reply")
	f.send(assistMessage("no", "/帮助"), "drop")
	f.restart()
	f.reject(zoneInput{Op: "dispatch-peek"})
	rows = append(rows, f.send(assistMessage("auto", "/继续"), "reply"))
	for _, r := range rows {
		confirmTextReply(f, r)
	}
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestReplyDeliveryUnknownSend(t *testing.T) {
	f := collectionStart(t, false)
	f.send(assistMessage("help", "/帮助"), "reply")
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	q := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true}, {}}})
	expectDrain(f, q, "unsure", true, 1500)
	f.restart()
	f.reject(q)
	f.reject(zoneInput{Op: "dispatch-peek"})
	f.reject(zoneInput{Op: "unsent", ID: q.ID})
}
