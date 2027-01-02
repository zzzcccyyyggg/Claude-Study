package main

import (
	"bytes"
	"maps"
	"slices"
	"testing"

	"wscompute/wxbridge"
)

const mentionBody = "[群「项目组」] 有人 @ 了小号，但那句话已经被后面的消息顶出屏幕，没看到。要的话请他再 @ 一次"

func lostMention(t *testing.T, via bool, speaker, text string) *collectionFlow {
	t.Helper()
	f := collectionStart(t, false)
	f.send(groupHintRoster("picked", "high", "主控", "张三", "李四"), "roster")
	f.view("主控")
	f.view("项目组(3)", "前天的发言")
	f.view("主控")
	if via {
		if pick := f.tick(bridgeTickInput{Mentions: []string{"项目组"}}); pick["selection"] != "switch-unread" || pick["to"] != "项目组" {
			t.Fatal("missing mention navigation", pick)
		}
	}
	frame := loopView("项目组(3)", text, "第二行")
	for i := range frame.Rows {
		frame.Rows[i].Sender = speaker
	}
	if final := f.tick(bridgeTickInput{Screen: frame}); final["alignment"] != "lost" {
		t.Fatal("no realignment", final)
	}
	return f
}

func mentionPeek(t *testing.T, f *collectionFlow) string {
	t.Helper()
	if len(f.z.turns) != 0 || f.z.sendCount() != 1 {
		t.Fatal("unexpected work or duplicate notice")
	}
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["to"] != "主控" || n["kind"] != "mention-off-screen" || !slices.Equal(n["parts"].([]string), []string{mentionBody}) {
		t.Fatalf("lost ownership: %v", n)
	}
	return n["id"].(string)
}

func TestGroupMentionOffscreen(t *testing.T) {
	f := lostMention(t, true, "李四", "今天新发言")
	id := mentionPeek(t, f)
	f.restart()
	if id != mentionPeek(t, f) {
		t.Fatal("lost original ID")
	}
	f = hostCycle(t, f, true)
	if id != mentionPeek(t, f) {
		t.Fatal("changed backup ID")
	}
	wire := turnsSnapshot(f)
	items, err := nativeList[nativeReply](wire[groupWaitKey], 256)
	if err != nil || len(items) != 1 || !groupNoticeID(items[0].ID) ||
		items[0] != (nativeReply{ID: items[0].ID, To: "主控", Text: mentionBody}) {
		t.Fatal("incompatible native warning", err)
	}
	f = hostCycle(t, f, false)
	next := mentionPeek(t, f)
	if next == id || !bytes.Equal(turnsSnapshot(f)[groupWaitKey], wire[groupWaitKey]) {
		t.Fatal("invalid native receipt identity")
	}
	f.reject(zoneInput{Op: "ack", ID: id})
	f.send(zoneInput{Op: "ack", ID: next}, "ack")
	f.restart()
	f.reject(zoneInput{Op: "dispatch-peek"})
	if f.z.sendCount() != 0 {
		t.Fatal("warning requeued after acknowledgement")
	}
}

func TestGroupMentionConditions(t *testing.T) {
	for _, tc := range []struct {
		name, who, text string
		via             bool
	}{
		{"ordinary-visit", "李四", "今天新发言", false},
		{"new-at", "李四", "@助手 新问题", true},
		{"other-at", "李四", "@另一个人 新问题", true},
		{"unlisted-at", "其他人", "@助手 新问题", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := lostMention(t, tc.via, tc.who, tc.text)
			if slices.ContainsFunc(f.z.dispatch.notes, func(n dispatchNote) bool { return n.kind == "mention-off-screen" }) || f.z.history.Events[len(f.z.history.Events)-1].MentionNotice {
				t.Fatal("warned without a lost mention")
			}
		})
	}
}

func TestGroupMentionHistory(t *testing.T) {
	f := lostMention(t, true, "李四", "今天新发言")
	h := *f.z.history
	h.Events = slices.Clone(h.Events)
	last := &h.Events[len(h.Events)-1]
	if last.Request.Op != "bridge-tick" || !last.MentionNotice {
		t.Fatal("missing event semantics")
	}
	last.MentionNotice = false
	if _, err := replayConnectionHistory(t, &h); err == nil {
		t.Fatal("accepted stripped decision")
	}
	last.MentionNotice = true
	h.Events[1].MentionNotice = true
	if _, err := replayConnectionHistory(t, &h); err == nil {
		t.Fatal("accepted misplaced decision")
	}
	h.Events[1].MentionNotice = false
	h.Events = h.Events[:len(h.Events)-1]
	old, err := replayConnectionHistory(t, &h)
	if err != nil {
		t.Fatal(err)
	}
	old.z.legacyMentionNotice = true
	old.send(last.Request, "bridge-tick")
	old.z.legacyMentionNotice = false
	archived := hostCycle(t, old, true)
	n := archived.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["parts"].([]string)[0] != "群「项目组」的提醒已不在当前画面，请联系发言人再 @ 一次。" {
		t.Fatal("old warning changed")
	}
	if !archived.z.history.Events[len(archived.z.history.Events)-1].MentionUpgrade {
		t.Fatal("first new operation did not record the upgrade")
	}
	migrated := hostCycle(t, archived, false)
	moved := migrated.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if moved["kind"] != "mention-off-screen" || moved["parts"].([]string)[0] != n["parts"].([]string)[0] {
		t.Fatal("old wording or type lost during migration")
	}
	migrated.reject(zoneInput{Op: "ack", ID: n["id"].(string)})
	archived.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	archived.restart()
	archived.reject(zoneInput{Op: "dispatch-peek"})
}

func TestGroupMentionNativeBinding(t *testing.T) {
	f := lostMention(t, true, "李四", "今天新发言")
	tree := turnsSnapshot(f)
	for _, mode := range []string{"no-index", "no-route", "switch-type", "body", "swap", "recipient", "member", "old"} {
		t.Run(mode, func(t *testing.T) {
			cp := maps.Clone(tree)
			m, err := readNativeIndex(cp)
			if err != nil || len(m.Replies) != 1 {
				t.Fatal("missing reference", err)
			}
			delete(cp, "snapshot.json")
			items, err := nativeList[nativeReply](cp[groupWaitKey], 256)
			if err != nil || len(items) != 1 {
				t.Fatal("missing message", err)
			}
			item := items[0]
			c := m.Replies[item.ID]
			revision := uint8(zoneRevision)
			switch mode {
			case "no-route":
				c.Route = replyRoute{}
			case "switch-type":
				item.Kind = "notice"
			case "body":
				item.Text = "新内容"
			case "swap":
				item.Text = groupNoticeBody
				item.Kind = "notice"
			case "recipient":
				item.To, c.To = "项目组", "项目组"
			case "member":
				c.Member = "张三"
			case "old":
				revision = 43
			}
			c.SHA256 = c.digest(item)
			m.Replies[item.ID] = c
			cp[groupWaitKey] = nativeJSON([]nativeReply{item})
			if mode != "no-index" {
				m.seal(cp)
			}
			h := zoneHistory{Version: 1, QueueClock: true, Epoch: f.z.now, SeedRevision: revision, Bridge: &bridgeSeed{Files: cp}}
			if _, err := replayConnectionHistory(t, &h); err == nil {
				t.Fatal("accepted changed warning")
			}
		})
	}
}

func TestGroupMentionWrongWindow(t *testing.T) {
	f := lostMention(t, true, "李四", "今天新发言")
	id := mentionPeek(t, f)
	peek := zoneInput{Op: "dispatch-peek"}
	n := f.send(peek, "notice")
	wrong := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "项目组(3)"})
	expectDrain(f, wrong, "retry", false, 0)
	f = hostCycle(t, f, true)
	expectDrain(f, wrong, "failed", true, 0)
	saved := zoneInput{Op: "unsent", ID: id}
	if got := f.send(saved, "unsent"); got["to"] != "主控" || got["text"] != mentionBody {
		t.Fatal("wrong archive")
	}
	issue := deliveryIssue(f, "unsent/")
	bad := deliveryObservation(issue, 0, wxbridge.ChatEvidence{Title: "项目组(3)"})
	expectDrain(f, bad, "retry", false, 0)
	f.restart()
	expectDrain(f, bad, "failed", true, 0)
	f.reject(peek)
	if f.z.unsentCount() != 1 {
		t.Fatal("secondary delivery warning generated a new archive")
	}
	f.send(groupHintRoster("picked", "high", "编辑", "张三", "李四"), "roster")
	f.restart()
	f.reject(saved)
	f.reject(peek)
	if len(listArchive(f, "unsent")) > 0 {
		t.Fatal("failed warning exposed after change of admin")
	}
}
