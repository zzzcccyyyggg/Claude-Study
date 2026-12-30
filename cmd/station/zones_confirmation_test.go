package main

import (
	"bytes"
	"maps"
	"slices"
	"strings"
	"testing"
	"wscompute/wxbridge"
)

func confirmGroupInput(id, text string) zoneInput {
	body := "@助手 " + text
	return zoneInput{Op: "message", Message: &wxbridge.Event{ID: id, Title: "项目组(3)", Sender: "张三", Side: "L", OCR: body, Notified: body}}
}

func confirmHead(f *collectionFlow, kind, to, text string) string {
	f.t.Helper()
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["kind"] != kind || n["to"] != to || !strings.Contains(strings.Join(n["parts"].([]string), ""), text) ||
		kind != "ack" && n["request"] != "" {
		f.t.Fatal(n)
	}
	return n["id"].(string)
}

func TestConfirmationReplacementAndCancellation(t *testing.T) {
	f := collectionStart(t, false)
	first := assistMessage("a", "")
	first.Message.OCR = "个人备忘"
	f.send(first, "reply")
	f.send(confirmGroupInput("b", "群通知"), "reply")
	f.send(assistMessage("c", "/取消"), "reply")
	f.send(assistMessage("d", "/ok"), "reply")
	f.restart()
	for _, g := range []*collectionFlow{f, hostCycle(t, f, true), hostCycle(t, f, false), nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))} {
		for i, want := range []string{"个人备忘", "群通知", "已取消", "没有等确认"} {
			kind := "confirm-prompt"
			if i >= 2 {
				kind = "confirm-result"
			}
			id := confirmHead(g, kind, "主控", want)
			if i == 1 && !strings.HasSuffix(g.z.dispatch.notes[0].text, "（替换了上一条等确认的）") {
				t.Fatal("replacement note missing")
			}
			g.send(zoneInput{Op: "ack", ID: id}, "ack")
		}
		g.restart()
		g.reject(zoneInput{Op: "dispatch-peek"})
		if len(g.z.turns) != 0 {
			t.Fatal("cancelled text submitted")
		}
	}
}

func TestConfirmationTimeAndPause(t *testing.T) {
	for _, sec := range []int{599, 600} {
		f := collectionStart(t, false)
		f.send(confirmGroupInput("a", "检查资料"), "reply")
		f.send(assistMessage("p", "/暂停"), "reply")
		f.send(assistMessage("q", "/确认"), "drop")
		f.reject(zoneInput{Op: "dispatch-peek"})
		f.send(zoneInput{Op: "advance", Seconds: sec}, "flushed")
		f.restart()
		resume := f.send(assistMessage("r", "/继续"), "reply")
		want := "forward"
		if sec == 600 {
			want = "reply"
		}
		f.send(assistMessage("s", "/确认"), want)
		id := confirmHead(f, "confirm-prompt", "主控", "检查资料")
		f.send(zoneInput{Op: "ack", ID: id}, "ack")
		confirmTextReply(f, resume)
		if sec == 600 {
			confirmHead(f, "confirm-result", "主控", "没有等确认")
			if len(f.z.turns) != 0 {
				t.Fatal("expired task ran")
			}
		} else {
			ack := confirmHead(f, "ack", "项目组", "张三")
			f.send(zoneInput{Op: "ack", ID: ack}, "ack")
			confirmHead(f, "confirm-sent", "主控", "已交给")
		}
	}
}

func TestConfirmationRosterChanges(t *testing.T) {
	for _, update := range []zoneInput{turnsRoster("乙方", "主控"), controlRoster("主控", "李四"), controlRoster("主控"),
		{Op: "roster", Roster: bytes.ReplaceAll(controlRoster("主控", "张三").Roster, []byte("助手"), []byte("小助手"))}} {
		f := collectionStart(t, false)
		f.send(turnsRoster("主控", "乙方"), "roster")
		f.send(confirmGroupInput("g", "名单更改"), "reply")
		id := confirmHead(f, "confirm-prompt", "主控", "名单更改")
		g := nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))
		for _, h := range []*collectionFlow{f, g} {
			h.send(update, "roster")
			h.send(turnsRoster("主控", "乙方"), "roster")
			h.restart()
			h.reject(zoneInput{Op: "ack", ID: id})
			h.reject(zoneInput{Op: "dispatch-peek"})
			h.send(assistMessage("late", "/确认"), "reply")
			confirmHead(h, "confirm-result", "主控", "没有等确认")
		}
	}
}

func TestConfirmationTargetChange(t *testing.T) {
	f := collectionStart(t, false)
	f.send(confirmGroupInput("g", "核对更新"), "reply")
	update := controlRoster("主控", "张三")
	update.Roster = bytes.ReplaceAll(update.Roster, []byte("codex"), []byte("claude"))
	f.send(update, "roster")
	f.restart()
	g := nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))
	id := confirmHead(g, "confirm-prompt", "主控", "核对更新")
	g.send(zoneInput{Op: "ack", ID: id}, "ack")
	r := g.send(assistMessage("ok", "确定。"), "forward")
	if r["agent"] != "claude" || r["peer"] != "项目组" {
		t.Fatal(r)
	}
}

func TestConfirmationGroupFull(t *testing.T) {
	f := collectionStart(t, false)
	peer, text := fillDispatchQueue(f, true)
	n := checkDispatchFull(f, peer, text)
	f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	f.send(zoneInput{Op: "advance", Seconds: 61}, "flushed")
	f.send(confirmGroupInput("new", "第六份"), "reply")
	id := confirmHead(f, "confirm-prompt", "主控", "第六份")
	f.send(zoneInput{Op: "ack", ID: id}, "ack")
	if r := f.send(assistMessage("ok", "/确认"), "reply"); r["reason"] != "queue_full" {
		t.Fatal(r)
	}
	f.restart()
	id = confirmHead(f, "queue-full", "项目组", "排满了")
	f.send(zoneInput{Op: "ack", ID: id}, "ack")
	f.reject(zoneInput{Op: "dispatch-peek"})
	if len(f.z.queue.Pending()) != 5 {
		t.Fatal("overflow admitted")
	}
}

func TestConfirmationNativeBindings(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	f.send(confirmGroupInput("g", "迁移"), "reply")
	f.send(assistMessage("ok", "/确认"), "forward")
	tree := turnsSnapshot(f)
	for _, g := range []*collectionFlow{nativeStoreFlow(t, nativeFresh(t, tree)), hostCycle(t, f, true), hostCycle(t, f, false)} {
		for _, v := range [][3]string{{"confirm-prompt", "主控", "迁移"}, {"ack", "项目组", "张三"}, {"confirm-sent", "主控", "已交给"}} {
			id := confirmHead(g, v[0], v[1], v[2])
			g.send(zoneInput{Op: "ack", ID: id}, "ack")
			g.restart()
		}
		g.reject(zoneInput{Op: "dispatch-peek"})
		if len(g.z.queue.Pending()) != 1 {
			t.Fatal("duplicate or missing task")
		}
	}
	for _, bad := range []string{"to", "slot", "toSlot", "peer", "member", "agent", "text", "kind", "class", "orphan", "duplicate", "sent"} {
		cp := maps.Clone(tree)
		m, e := readNativeIndex(cp)
		if e != nil {
			t.Fatal(e)
		}
		rows, e := nativeList[nativeReply](cp[completedSendq], 256)
		if e != nil || len(rows) != 3 || len(m.Confirmations) != 2 {
			t.Fatal(rows, e)
		}
		id := rows[0].ID
		c := m.Confirmations[id]
		switch bad {
		case "to":
			c.To = "乙方"
			c.ToSlot = "2"
			rows[0].To = c.To
		case "slot":
			c.Slot = "g2"
		case "toSlot":
			c.ToSlot = "2"
		case "peer":
			c.Peer = "乙方"
		case "member":
			c.Member = "王五"
		case "agent":
			c.Agent = "claude"
		case "text":
			rows[0].Text = "不是确认提示"
		case "kind":
			rows[0].Kind = "confirm-prompt"
		case "class":
			c.Kind = "confirm-result"
		case "orphan":
			id = "extra"
		case "duplicate":
			m.QueueFull = map[string]nativeQueueFull{id: {}}
		case "sent":
			rows[2].Text = rows[0].Text
		}
		m.Confirmations[id] = c
		cp[completedSendq] = nativeJSON(rows)
		delete(cp, "snapshot.json")
		m.seal(cp)
		if collectionStart(t, false).z.loadBridgeSeed(&bridgeSeed{Files: cp}) == nil {
			t.Fatal("accepted", bad)
		}
	}
	bare := maps.Clone(tree)
	delete(bare, "snapshot.json")
	g := nativeStoreFlow(t, nativeFresh(t, bare))
	n := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["kind"] != "notice" || n["to"] != "主控" || !slices.Equal(n["parts"].([]string), []string{f.z.dispatch.notes[0].text}) {
		t.Fatal(n)
	}
}
