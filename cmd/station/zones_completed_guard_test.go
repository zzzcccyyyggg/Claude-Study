package main

import (
	"bytes"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

const completedSendq = nativeRoot + "sendq.json"

// Use the actual selected members and an assistant-written reply. The
// extraction summary alone cannot recover this message or the file order.
func completedBatch(f *collectionFlow, names, bodies []string) []string {
	f.t.Helper()
	return completedBatchWithText(f, names, bodies, "以下为整理结果。"+strings.Repeat("按指定顺序核对。", 211)+"请核对末段。", 2)
}

func completedBatchWithText(f *collectionFlow, names, bodies []string, text string, count int) []string {
	f.t.Helper()
	sent, paths := multiGetSource(f, "claude", names, bodies)
	get := multiGetInput(sent, paths...)
	f.send(get, "pc-get")
	f.send(assistCommand(get.ID, text), "assistant")
	v := f.z.turns[get.ID]
	r, ok := f.z.queue.PendingReply(get.ID)
	if !ok || r.Text != text || v.presented || v.decision != nil || v.stationAnswer != "" || v.output == nil {
		f.t.Fatal("expected an answered, unpresented turn")
	}
	parts, truncated := f.z.splitReply(r.Text, v)
	if truncated || len(parts) != count {
		f.t.Fatal("unexpected segment count", len(parts), count)
	}
	return parts
}

func completedFlow(t *testing.T, auto bool) *collectionFlow {
	t.Helper()
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	nativeConnection(f, fmt.Sprintf(`{"outAuto":%t}`, auto), "")
	return f
}

func TestCompletedGuardBatch(t *testing.T) {
	for _, auto := range []bool{false, true} {
		t.Run(fmt.Sprintf("outAuto=%t", auto), func(t *testing.T) {
			f := completedFlow(t, auto)
			names := []string{"z.txt", "嵌套/b.txt", "甲.txt", "c.txt", "a.txt", "d.txt", "e.txt"}
			bodies := []string{"第一页首件", "子目录内容", "三", "四", "五", "六", "后一页"}
			parts := completedBatch(f, names, bodies)
			tree := turnsSnapshot(f)
			if len(f.z.offers) != 0 || len(f.z.dispatch.notes) != 0 || len(f.z.queue.Pending()) != 0 {
				t.Fatal("export changed the source queue")
			}
			g, err := handoffGuardImport(t, tree)
			if err != nil {
				t.Fatal(err)
			}
			// Take the same unpresented reply through both ordinary formats.
			g = hostCycle(t, g, false)
			status := g.send(zoneInput{Op: "assistant-status", Mode: "collect"}, "assistant-status")
			if len(status["items"].([]row)) != 0 || len(g.z.slots) != 0 || len(g.z.offers) != 0 {
				t.Fatal("finished work became executable or claimable", status)
			}
			peek := zoneInput{Op: "dispatch-peek"}
			wait := g.send(peek, "waiting")
			g.reject(assistCommand(wait["request"].(string), "重复答复"))
			early := g.send(dispatchMsg("early", "/取 z.txt"), "reply")
			if early["attachment"] != nil {
				t.Fatal("offered an unstable file")
			}
			g.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
			g.send(peek, "waiting")
			g.restart()
			g.send(zoneInput{Op: "advance", Seconds: 1}, "flushed")
			if !auto {
				parts = append(parts, expectedOffer("z.txt", len(bodies[0])))
			}
			for i, selected := range names {
				action := "notice"
				if i == 0 {
					action = "outbox"
				}
				n := g.send(peek, action)
				base := path.Base(selected)
				decision, ok := n["file"].(wxbridge.FileDecision)
				if !ok || decision.Name != base || n["to"] != "主控" {
					t.Fatal("wrong output order or private contact", i, n)
				}
				if i == 0 {
					if n["request"] != wait["request"] || !slices.Equal(n["parts"].([]string), parts) {
						t.Fatal("changed the assistant's reply")
					}
					// One failed claim predates the six trailing output notices.
					if again := g.send(peek, action); again["id"] != n["id"] || len(g.z.dispatch.notes) != len(names) {
						t.Fatal("duplicate output on repeated presentation")
					}
				} else if n["kind"] != "output" {
					t.Fatal("unexpected trailing notice", n)
				}
				if auto {
					file, ok := n["attachment"].(*labFile)
					if !ok || file.Name != base || !bytes.Equal(file.Data, []byte(bodies[i])) || decision.Status != "queued" {
						t.Fatal("wrong automatic attachment", i)
					}
				} else if n["attachment"] != nil || decision.Status != "offered" || !slices.Contains(n["parts"].([]string), expectedOffer(base, len(bodies[i]))) {
					t.Fatal("wrong manual offer", i, n)
				}
				g.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
				if i == 0 {
					g.restart()
					confirmTextReply(g, early)
				}
			}
			g.reject(peek)
			if !auto {
				other := dispatchMsg("different-private", "/取 b.txt")
				other.Message.Title = "乙方"
				got := g.send(other, "reply")
				if got["attachment"] != nil {
					t.Fatal("cross-contact claim")
				}
				confirmTextReply(g, got)
				for i := len(names) - 1; i >= 0; i-- {
					name := path.Base(names[i])
					c := g.send(dispatchMsg("claim-"+name, "/取 "+name), "reply")
					file, ok := c["attachment"].(*labFile)
					if !ok || file.Name != name || string(file.Data) != bodies[i] {
						t.Fatal("wrong private claim", name)
					}
				}
			}
			g.restart()
			g.reject(peek)
			if len(g.z.slots) != 0 || len(g.z.offers) != 0 || len(g.z.queue.Pending()) != 0 {
				t.Fatal("restored a worker, offer, or finished request")
			}
		})
	}
}

func TestCompletedGuardTwoFinals(t *testing.T) {
	f := completedFlow(t, true)
	a, pa := multiGetSource(f, "claude", []string{"a1.txt", "a2.txt"}, []string{"甲一", "甲二"})
	b, pb := multiGetSource(f, "codex", []string{"b1.txt", "b2.txt"}, []string{"乙一", "乙二"})
	f.send(multiGetInput(a, pa...), "pc-get")
	f.send(multiGetInput(b, pb...), "pc-get")
	// Complete in reverse submission order. The additional attachments
	// only enter the notice queue when the two replies are presented.
	f.send(assistCommand(b["id"].(string), "先答乙"), "assistant")
	f.send(assistCommand(a["id"].(string), "后答甲"), "assistant")
	tree := turnsSnapshot(f)
	g, err := handoffGuardImport(t, tree)
	if err != nil {
		t.Fatal(err)
	}
	again := turnsSnapshot(g)
	if !bytes.Equal(tree[completedSendq], again[completedSendq]) {
		t.Fatal("re-exporting changed the order or identity of the messages")
	}
	g.restart()
	g.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	peek := zoneInput{Op: "dispatch-peek"}
	for _, want := range []struct{ action, name, body, text string }{
		{"outbox", "b1.txt", "乙一", "先答乙"},
		{"outbox", "a1.txt", "甲一", "后答甲"},
		{"notice", "b2.txt", "乙二", ""},
		{"notice", "a2.txt", "甲二", ""},
	} {
		msg := g.send(peek, want.action)
		file, ok := msg["attachment"].(*labFile)
		if !ok || file.Name != want.name || string(file.Data) != want.body || msg["to"] != "主控" ||
			!strings.Contains(strings.Join(msg["parts"].([]string), ""), want.text) {
			t.Fatal("attachment crossed completed turns", msg)
		}
		g.send(zoneInput{Op: "ack", ID: msg["id"].(string)}, "ack")
		g.restart()
	}
	g.reject(peek)
}

func TestCompletedGuardOrderAndSuspension(t *testing.T) {
	f := completedFlow(t, false)
	first := f.send(assistMessage("first", "@codex 先答复"), "forward")
	id := first["id"].(string)
	f.send(assistCommand(id, ""), "assistant")
	f.send(assistCommand(id, "先发的正文"), "assistant")
	parts := completedBatch(f, []string{"z.txt", "a.txt"}, []string{"甲件", "乙件"})
	next := f.send(assistMessage("next", "@claude 同一线程下一问"), "forward")
	f.send(assistCommand(next["id"].(string), ""), "assistant")
	tree := turnsSnapshot(f)
	g, err := handoffGuardImport(t, tree)
	if err != nil {
		t.Fatal(err)
	}
	g.restart()
	status := g.send(zoneInput{Op: "assistant-status", Mode: "collect"}, "assistant-status")["items"].([]row)
	if len(status) != 1 || status[0]["thread"] != "ext-claude" || status[0]["next"] != "wait" || status[0]["has_result"] != false {
		t.Fatal("wrong next assistant turn", status)
	}
	peek := zoneInput{Op: "dispatch-peek"}
	n := g.send(peek, "notice")
	if n["kind"] != "answer" || !strings.Contains(n["parts"].([]string)[0], "先发的正文") {
		t.Fatal(n)
	}
	g.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	g.send(peek, "waiting")
	g.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	n = g.send(peek, "notice")
	if n["kind"] != "ack" || n["request"] != status[0]["id"] {
		t.Fatal("next request lost its acknowledgment", n)
	}
	g.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	g.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	g.reject(peek)
	g.send(zoneInput{Op: "file-link"}, "file-link")
	n = g.send(peek, "outbox")
	if n["request"] == status[0]["id"] || !slices.Equal(n["parts"].([]string), append(parts, expectedOffer("z.txt", len("甲件")))) {
		t.Fatal("resumed reply no longer belongs to the previous turn")
	}
}

func TestCompletedGuardRenamed(t *testing.T) {
	f := deferredFlow(t)
	const dest = "交付.zip"
	d := deferredZIP(f, "claude", "样本.txt", "改名后仍属于原私聊")
	data := d.download(f, dest)
	f.send(zoneInput{Op: "assistant", ID: d.id, Assistant: &assistantInput{UseResult: true}}, "assistant")
	// The old scanner had enough time, but no presentation occurred.
	// Restoring a new delivery channel requires a fresh second sample.
	f.send(zoneInput{Op: "advance", Seconds: 5}, "flushed")
	tree := turnsSnapshot(f)
	if !bytes.Equal(tree[nativeOutputRoot+dest], data) || tree[nativeOutputRoot+path.Base(d.source)] != nil {
		t.Fatal("unexpected renamed output bytes")
	}
	meta, err := readNativeIndex(tree)
	if err != nil {
		t.Fatal(err)
	}
	broken := handoffGuardEdit{tree: maps.Clone(tree), index: meta}
	broken.tree[nativeOutputRoot+path.Base(d.source)] = data
	delete(broken.tree, nativeOutputRoot+dest)
	if _, err := handoffGuardImport(t, broken.reseal()); err == nil {
		t.Fatal("accepted the station name in place of the delivery name")
	}
	g, err := handoffGuardImport(t, tree)
	if err != nil {
		t.Fatal(err)
	}
	g.restart()
	peek := zoneInput{Op: "dispatch-peek"}
	g.send(peek, "waiting")
	g.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	note := g.send(peek, "outbox")
	offer, ok := note["file"].(wxbridge.FileDecision)
	if !ok || offer.Name != dest || note["to"] != "主控" {
		t.Fatal("lost renamed output", note)
	}
	g.send(zoneInput{Op: "ack", ID: note["id"].(string)}, "ack")
	if c := g.send(dispatchMsg("original", "/取 "+path.Base(d.source)), "reply"); c["attachment"] != nil {
		t.Fatal("station name acted as alias")
	}
	c := g.send(dispatchMsg("renamed", "/取 "+dest), "reply")
	file, ok := c["attachment"].(*labFile)
	if !ok || file.Name != dest || !bytes.Equal(file.Data, data) {
		t.Fatal("lost renamed archive")
	}
}

type completedGuardEdit struct {
	handoffGuardEdit
	key   string
	final nativeFinal
	rows  []nativeReply
}

func completedGuardCopy(t *testing.T, f *collectionFlow, tree wxbridge.BridgeTree) *completedGuardEdit {
	t.Helper()
	meta, err := readNativeIndex(tree)
	if err != nil || len(meta.Finals) != 1 || len(meta.Tasks) != 0 || len(meta.Outputs) != 0 || len(meta.Stages) != 0 {
		t.Fatal("expected a single completed response and no delivery", err)
	}
	rows, err := nativeList[nativeReply](tree[completedSendq], 256)
	if err != nil || len(rows) != 2 || rows[0].Kind != "" || rows[1].Kind != "" || rows[0].To != "主控" || rows[1].Target != "claude" {
		t.Fatal("expected two native sendq segments", err)
	}
	key := rows[0].ID
	final, ok := meta.Finals[key]
	if !ok || final.Start != 0 || final.Count != 2 || final.Thread != "ext-claude" || final.Text == "" ||
		len(final.Result.Files) != 2 || final.Result.Files[0].Name != "z.txt" || final.Result.Files[1].Name != "a.txt" ||
		!final.Result.Batch || final.Result.Binding != f.z.finalBinding(final, rows) {
		t.Fatal("wrong reply binding")
	}
	delete(meta.Finals, key)
	return &completedGuardEdit{handoffGuardEdit: handoffGuardEdit{tree: maps.Clone(tree), index: meta}, key: key, final: final, rows: rows}
}

func (e *completedGuardEdit) save() wxbridge.BridgeTree {
	if e.key != "" {
		e.index.Finals[e.key] = e.final
	}
	e.tree[completedSendq] = nativeJSON(e.rows)
	return e.reseal()
}

func TestCompletedGuardBindings(t *testing.T) {
	f := completedFlow(t, false)
	completedBatch(f, []string{"z.txt", "内层/a.txt"}, []string{"甲件", "乙件"})
	tree := turnsSnapshot(f)
	if sent, err := wxbridge.DecodeNativeSent(tree[nativeRoot+"sent.json"]); err != nil || len(sent) != 0 {
		t.Fatal("expected an empty sent baseline", err)
	}
	if _, err := handoffGuardImport(t, completedGuardCopy(t, f, tree).save()); err != nil {
		t.Fatal("unmodified delivery failed to load", err)
	}
	for _, tc := range []struct {
		name string
		edit func(*completedGuardEdit)
	}{
		{"no-binding", func(e *completedGuardEdit) { e.key = "" }},
		{"wrong-key", func(e *completedGuardEdit) { e.key = e.rows[1].ID }},
		{"orphan", func(e *completedGuardEdit) { e.index.Finals["other"] = e.final }},
		{"changed-binding", func(e *completedGuardEdit) { e.final.Result.Binding = strings.Repeat("0", 64) }},
		{"moved-to-other-chat", func(e *completedGuardEdit) {
			e.final.Slot, e.final.Thread = "2", "ext-claude-2"
			for i := range e.rows {
				e.rows[i].To = "乙方"
			}
		}},
		{"moved-in-queue", func(e *completedGuardEdit) {
			e.rows = append([]nativeReply{{ID: "first", To: "乙方", Text: "插入的通知"}}, e.rows...)
		}},
		{"missing-tail", func(e *completedGuardEdit) { e.rows = e.rows[:1] }},
		{"tail-id", func(e *completedGuardEdit) { e.rows[1].ID = "another-id" }},
		{"changed-order", func(e *completedGuardEdit) {
			files := e.final.Result.Files
			files[0], files[1] = files[1], files[0]
		}},
		{"replaced-even-with-digest", func(e *completedGuardEdit) {
			data := []byte("替换")
			e.tree[nativeOutputRoot+"a.txt"] = data
			e.final.Result.Files[1].SHA256 = digestFile(data)
		}},
		{"missing-member", func(e *completedGuardEdit) { delete(e.tree, nativeOutputRoot+"a.txt") }},
		{"unexpected-member", func(e *completedGuardEdit) { e.tree[nativeOutputRoot+"别的文件.txt"] = []byte("无属主") }},
		{"no-sent-baseline", func(e *completedGuardEdit) { delete(e.tree, nativeRoot+"sent.json") }},
		{"already-sent", func(e *completedGuardEdit) { e.tree[nativeRoot+"sent.json"] = nativeJSON(e.final.Result.Files[:1]) }},
		{"already-seen-metadata", func(e *completedGuardEdit) {
			f := e.final.Result.Files[0]
			e.tree[nativeRoot+"sent.json"] = nativeJSON([]row{{"name": f.Name, "size": f.Size, "mtime_ns": f.MTimeNS, "sha256": nil}})
		}},
		{"already-claimed", func(e *completedGuardEdit) {
			v := e.final.Result.Files[1]
			e.tree[nativeRoot+"peers/2/got.json"] = nativeJSON([]wxbridge.NativeGot{{Name: v.Name, SHA256: v.SHA256, T: e.index.At.Unix()}})
		}},
		{"workspace-collision", func(e *completedGuardEdit) {
			v := e.final.Result.Files[0]
			e.index.Outputs = []nativeOutput{{Name: v.Name, Owners: []string{"乙方"}, State: "offered", Once: true, ModifiedNS: v.MTimeNS, SHA256: v.SHA256}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := completedGuardCopy(t, f, tree)
			tc.edit(e)
			if _, err := handoffGuardImport(t, e.save()); err == nil {
				t.Fatal("accepted inconsistent completed response")
			}
		})
	}
}

// Regenerate both checksums. Queue ownership, part formatting and the
// original unannounced output must still be internally consistent.
func TestCompletedGuardStructure(t *testing.T) {
	f := completedFlow(t, false)
	completedBatch(f, []string{"z.txt", "内层/a.txt"}, []string{"甲件", "乙件"})
	tree := turnsSnapshot(f)
	for _, tc := range []struct {
		name string
		edit func(*completedGuardEdit)
	}{
		{"wrong-thread", func(e *completedGuardEdit) { e.final.Thread = "ext-codex" }},
		{"wrong-slot", func(e *completedGuardEdit) { e.final.Slot = "2" }},
		{"missing-recipient", func(e *completedGuardEdit) { e.rows[0].To = "" }},
		{"second-recipient", func(e *completedGuardEdit) { e.rows[1].To = "乙方" }},
		{"second-target", func(e *completedGuardEdit) { e.rows[1].Target = "codex" }},
		{"notice-as-answer", func(e *completedGuardEdit) { e.rows[0].Kind = "notice" }},
		{"file-on-segment", func(e *completedGuardEdit) { e.rows[1].Path = "a.txt" }},
		{"duplicate-id", func(e *completedGuardEdit) { e.rows[1].ID = e.rows[0].ID }},
		{"changed-text", func(e *completedGuardEdit) { e.final.Text = "替换后的答复" }},
		{"changed-last-segment", func(e *completedGuardEdit) { e.rows[1].Text += "改" }},
		{"invalid-offset", func(e *completedGuardEdit) { e.final.Start = -1 }},
		{"overflow-offset", func(e *completedGuardEdit) { e.final.Start = int(^uint(0) >> 1) }},
		{"empty-span", func(e *completedGuardEdit) { e.final.Count = 0 }},
		{"incomplete-span", func(e *completedGuardEdit) { e.final.Count = 1 }},
		{"duplicate-member", func(e *completedGuardEdit) {
			e.final.Result.Files[1] = e.final.Result.Files[0]
			delete(e.tree, nativeOutputRoot+"a.txt")
		}},
		{"wrong-size", func(e *completedGuardEdit) { e.final.Result.Files[1].Size++ }},
		{"future-file", func(e *completedGuardEdit) {
			for i := range e.final.Result.Files {
				e.final.Result.Files[i].MTimeNS = e.index.At.UnixNano() + 1
			}
		}},
		{"different-content", func(e *completedGuardEdit) { e.tree[nativeOutputRoot+"a.txt"] = []byte("替换") }},
		{"no-files", func(e *completedGuardEdit) {
			for _, v := range e.final.Result.Files {
				delete(e.tree, nativeOutputRoot+v.Name)
			}
			e.final.Result.Files = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := completedGuardCopy(t, f, tree)
			tc.edit(e)
			e.final.Result.Binding = f.z.finalBinding(e.final, e.rows)
			if _, err := handoffGuardImport(t, e.save()); err == nil {
				t.Fatal("accepted an inconsistent reply with refreshed checksums")
			}
		})
	}
}
