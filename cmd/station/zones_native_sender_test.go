package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"wscompute/orca"
	"wscompute/wxbridge"
)

const nativeSenderQueue = nativeRoot + "peers/g1/queue/codex.json"

func groupSenderSeed(state, sender, text string) wxbridge.BridgeTree {
	item := nativeRequest{ID: "same-group", At: "1700000000", State: state, Sender: sender, Text: text, Acked: true}
	if state == "sent" {
		item.Before = &orca.SavedScreen{Handle: "term_signed", Text: text, Lines: []string{}}
		item.SentAt = item.At
	}
	return wxbridge.BridgeTree{
		nativeControl:     []byte(`{"contacts":[{"name":"主控"}],"groups":[{"name":"合成组","self":"＠助手","agent":"codex","members":["@甲","乙","Bob"]}]}`),
		nativeSenderQueue: nativeJSON([]nativeRequest{item}),
	}
}

func TestNativeGroupSenderIntake(t *testing.T) {
	g := collectionStart(t, false)
	g.send(groupNamesRoster("＠助手", "@甲", "乙"), "roster")
	file := groupNamesMessage("file", "甲", "")
	file.Message.Attachment = &wxbridge.Attachment{Name: "清单.txt", Data: []byte("内容")}
	photo := groupNamesMessage("photo", "甲", "")
	photo.Message.Media, photo.Message.OCR = true, "@助手"
	for _, q := range []zoneInput{
		file, photo, groupNamesMessage("system", "", "@助手 加入群聊"),
		groupNamesMessage("location", "乙", "[位置]"),
	} {
		g.send(q, "drop")
	}
	if len(g.z.queue.Pending()) != 0 {
		t.Fatal("queued group media or an unsigned event")
	}
	g.send(groupNamesMessage("direct", "甲", "@助手 地点[位置]"), "forward")
	ocr := groupNamesMessage("ocr", "乙", "")
	ocr.Message.OCR = "@助手 请核对"
	g.send(ocr, "reply")
	g.restart()
	g.send(assistMessage("confirmed", "/确认"), "forward")
	tree, err := g.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	g, err = loadRetrySeed(t, tree)
	if err != nil {
		t.Fatal(err)
	}
	g.restart()
	p := g.z.queue.Pending()
	if len(p) != 2 || p[0].Text != "甲：地点[位置]" || g.z.turns[p[0].ID].member != "甲" ||
		p[1].Text != "乙：请核对" || g.z.turns[p[1].ID].member != "乙" {
		t.Fatal("lost the live or confirmed speaker on cold restore", p)
	}
}

func TestNativeGroupSenderImport(t *testing.T) {
	for _, state := range []string{"queued", "sending", "sent"} {
		t.Run(state, func(t *testing.T) {
			for _, tc := range []struct{ sender, text string }{
				{"乙", "甲：请核对"}, {"bob", "bob：请核对"}, {"@甲", "@甲：请核对"},
				{"", "甲：请核对"}, {"甲", "请核对"}, {"甲", "甲:请核对"}, {"甲", "甲：   "},
			} {
				if _, err := loadRetrySeed(t, groupSenderSeed(state, tc.sender, tc.text)); err == nil {
					t.Fatal("restored a group request without matching evidence", tc)
				}
			}
			g, err := loadRetrySeed(t, groupSenderSeed(state, "甲", "甲：乙：核对地点[位置]"))
			if err != nil {
				t.Fatal(err)
			}
			g.restart()
			if state != "sending" {
				tree, err := g.z.nativeSnapshot()
				if err != nil {
					t.Fatal(err)
				}
				g, err = loadRetrySeed(t, tree)
				if err != nil {
					t.Fatal(err)
				}
				p := g.z.queue.Pending()[0]
				if p.Text != "甲：乙：核对地点[位置]" || g.z.turns[p.ID].member != "甲" {
					t.Fatal("changed group sender or quoted text", p)
				}
				if state == "queued" {
					tickSent(g)
				}
				g.send(assistCommand(p.ID, "已核对"), "assistant")
			}
			g.restart()
			peek := zoneInput{Op: "dispatch-peek"}
			out := g.send(peek, "outbox")
			parts := out["parts"].([]string)
			if out["to"] != "合成组" || len(parts) != 1 || !strings.HasPrefix(parts[0], "甲：") ||
				strings.Contains(parts[0], "没有重发") != (state == "sending") {
				t.Fatal("wrong group answer after restart", out)
			}
			g.send(zoneInput{Op: "ack", ID: out["id"].(string)}, "ack")
			g.restart()
			g.reject(peek)
		})
	}
}

func TestNativeGroupSenderFollowerAndSnapshot(t *testing.T) {
	tree := groupSenderSeed("queued", "甲", "甲：请核对")
	items, err := nativeList[nativeRequest](tree[nativeSenderQueue], orca.QueueLimit)
	if err != nil {
		t.Fatal(err)
	}
	later := items[0]
	later.ID, later.Sender = "second", "乙"
	tree[nativeSenderQueue] = nativeJSON(append(items, later))
	if _, err := loadRetrySeed(t, tree); err == nil {
		t.Fatal("trusted the rest of the queue after checking the head")
	}
	later.Text = "乙：请核对"
	tree[nativeSenderQueue] = nativeJSON(append(items, later))
	g, err := loadRetrySeed(t, tree)
	if err != nil {
		t.Fatal(err)
	}
	out, err := g.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	m, err := readNativeIndex(out)
	if err != nil {
		t.Fatal(err)
	}
	out[nativeSenderQueue] = bytes.Replace(out[nativeSenderQueue], []byte(`"sender":"乙"`), []byte(`"sender":"甲"`), 1)
	delete(out, "snapshot.json")
	m.seal(out)
	if _, err := loadRetrySeed(t, out); err == nil {
		t.Fatal("reindexed queue reassigned a follower to another group member")
	}
}

func TestNativeGroupSenderPrivateText(t *testing.T) {
	tree := groupSenderSeed("queued", "甲", "甲：群里")
	delete(tree, nativeSenderQueue)
	tree[nativeRoot+"queue/codex.json"] = []byte(`[{"id":"private","at":1700000000,"state":"queued","text":"无署名正文","acked":true},{"id":"quoted","at":1700000000,"state":"queued","text":"甲：私聊引用","acked":true}]`)
	g, err := loadRetrySeed(t, tree)
	if err != nil {
		t.Fatal(err)
	}
	g.restart()
	for _, text := range []string{"无署名正文", "甲：私聊引用"} {
		p := g.z.queue.Pending()[0]
		if p.Text != text || g.z.turns[p.ID].member != "" {
			t.Fatal("inferred a group owner from private text", p)
		}
		tickSent(g)
		g.send(assistCommand(p.ID, "收到"), "assistant")
		r := g.send(zoneInput{Op: "dispatch-peek"}, "outbox")
		if r["to"] != "主控" || r["parts"].([]string)[0] != "[codex] 收到" {
			t.Fatal("changed private reply", r)
		}
		g.send(zoneInput{Op: "ack", ID: r["id"].(string)}, "ack")
		g.restart()
	}
}

func TestNativeGroupSenderV35Receipts(t *testing.T) {
	g := collectionStart(t, false)
	seed := &bridgeSeed{Files: groupSenderSeed("queued", "乙", "甲：请核对")}
	g.z.legacyV35 = true
	g.z.history.QueueClock = true
	g.z.history.SeedRevision, g.z.history.Bridge = 35, seed
	if err := g.z.loadBridgeSeed(seed); err != nil {
		t.Fatal(err)
	}
	id := tickSent(g)["id"].(string)
	g.send(assistCommand(id, "旧答复"), "assistant")
	peek := zoneInput{Op: "dispatch-peek"}
	out := g.send(peek, "outbox")
	if out["parts"].([]string)[0] != "乙：旧答复" {
		t.Fatal("fixture did not reproduce old reply", out)
	}
	for i := range g.z.history.Events {
		g.z.history.Events[i].Revision = 35
	}
	original := nativeJSON(g.z.history.Events)
	g.restart()
	g.reject(peek)
	g.reject(zoneInput{Op: "ack", ID: out["id"].(string)})
	g = hostCycle(t, g, true)
	if !bytes.Equal(original, nativeJSON(g.z.history.Events)) {
		t.Fatal("changed the results of existing operations")
	}
	g.reject(peek)
}

func TestNativeGroupSenderV35(t *testing.T) {
	for _, state := range []string{"queued", "sending", "sent"} {
		t.Run(state, func(t *testing.T) {
			tree := groupSenderSeed(state, "乙", "甲：请核对")
			if state == "queued" {
				tree[nativeRoot+"sendq.json"] = []byte(`[{"id":"early","text":"乙：已开始处理","kind":"ack","to":"合成组","target":"codex"}]`)
			}
			now := time.Unix(1700000000, 0).UTC()
			h := &zoneHistory{Version: 1, QueueClock: true, Epoch: now, SeedRevision: 35, Bridge: &bridgeSeed{Files: tree}}
			g, err := replayConnectionHistory(t, h)
			if err != nil {
				t.Fatal(err)
			}
			g.restart()
			if _, err := g.z.nativeSnapshot(); err == nil {
				t.Fatal("exported an ambiguous request without its legacy history")
			}
			g = hostCycle(t, g, true)
			if len(g.z.turns) != 1 || g.z.legacyV35 {
				t.Fatal("lost old data or leaked old rules")
			}
			for id, turn := range g.z.turns {
				if !turn.unverifiedGroupSender || turn.member != "乙" || g.z.permitted(turn) {
					t.Fatal("rewrote or reactivated the old group request")
				}
				g.reject(assistCommand(id, "误投的答复"))
			}
			if got := tickCollected(g, 0); len(got) != 0 {
				t.Fatal("submitted ambiguous work", got)
			}
			peek := zoneInput{Op: "dispatch-peek"}
			g.reject(peek)
			id := g.send(assistMessage("new-private", "另一个问题"), "forward")["id"].(string)
			g.send(assistCommand(id, "私聊已处理"), "assistant")
			r := g.send(peek, "outbox")
			if r["to"] != "主控" || r["request"] != id {
				t.Fatal("blocked an unrelated chat", r)
			}
			g.send(zoneInput{Op: "ack", ID: r["id"].(string)}, "ack")
			g.restart()
			g.reject(peek)
		})
	}
}

func TestNativeGroupSenderStoppedAck(t *testing.T) {
	for _, legacyStop := range []bool{false, true} {
		g := collectionStart(t, false)
		tree := groupSenderSeed("queued", "乙", "甲：请核对")
		tree[nativeRoot+"sendq.json"] = []byte(`[{"id":"early","text":"乙：已开始处理","kind":"ack","to":"合成组","target":"codex"}]`)
		seed := &bridgeSeed{Files: tree}
		g.z.legacyV35 = true
		g.z.history.QueueClock = true
		g.z.history.SeedRevision, g.z.history.Bridge = 35, seed
		if err := g.z.loadBridgeSeed(seed); err != nil {
			t.Fatal(err)
		}
		if !legacyStop {
			g.restart()
		}
		if stop := g.send(assistMessage("stop", "/停 合成组"), "reply"); stop["discarded"] != 1 {
			t.Fatal(stop)
		}
		if legacyStop {
			g.z.history.Events[0].Revision = 35
		}
		g.restart()
		peek := zoneInput{Op: "dispatch-peek"}
		n := g.send(peek, "notice")
		if n["to"] != "主控" || n["kind"] != "reply" {
			t.Fatal("stopping a request released its mismatched group ack", legacyStop, n)
		}
		g.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
		g.restart()
		g.reject(peek)
		if _, err := g.z.nativeSnapshot(); err == nil {
			t.Fatal("detached an ambiguous early ack from history")
		}
		hostCycle(t, g, true).reject(peek)
	}
}
