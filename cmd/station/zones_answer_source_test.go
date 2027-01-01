package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/png"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

const hiddenReport = "已完成\nSaved to: file:///data/transfer/out/日报.txt"

// Emit only the tested public fields and fingerprints for the offline
// source comparator. No screen contents or generated paths enter the log.
func answerFingerprint(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func observeAnswerFile(t *testing.T, body, note row) {
	t.Helper()
	result := row{"shown": answerFingerprint(body["parts"].([]string)[0]), "to": body["to"], "recipient": note["to"]}
	if file, ok := note["attachment"].(*labFile); ok {
		result["found"] = file.Name
	} else {
		result["missing"] = note["file"].(wxbridge.FileDecision).Name
		result["message"] = answerFingerprint(note["parts"].([]string)[0])
	}
	t.Logf("answer-pair %s", nativeJSON(result))
}

func observeAnswerFailure(f *collectionFlow, n, saved, issue row, exported *nativeReply) {
	f.t.Helper()
	entries := listArchive(f, "unsent")
	if len(entries) != 1 || entries[0]["to"] != saved["to"] {
		f.t.Fatal("wrong archive identity")
	}
	name := entries[0]["name"].(string)
	caption := strings.Replace(issue["parts"].([]string)[0], "unsent/"+name, "unsent/<file>", 1)
	result := row{
		"text": answerFingerprint(n["parts"].([]string)[0]), "to": n["to"],
		"saved": answerFingerprint(saved["text"].(string)), "saved_to": saved["to"],
		"message": answerFingerprint(caption), "recipient": issue["to"],
	}
	if exported != nil {
		result["wire"] = row{"to": exported.To, "target": exported.Target, "kind": exported.Kind, "text": answerFingerprint(exported.Text)}
	}
	f.t.Logf("answer-pair %s", nativeJSON(result))
}

func TestAnswerSourceHiddenFile(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(collectionMsg("report"), "forward")["id"].(string)
	f.send(directoryPut("日报.txt", "verified data"), "workspace-output")
	f.send(zoneInput{Op: "act", ID: id, Answer: hiddenReport}, "completed")
	peek := zoneInput{Op: "dispatch-peek"}
	body := f.send(peek, "outbox")
	if parts := body["parts"].([]string); len(parts) != 1 || parts[0] != "[codex] 已完成" {
		t.Fatal("display still includes process text")
	}
	if raw, _ := f.z.turns[id].terminal.ConsumeArchiveSource(); raw != "" || bytes.Count(nativeJSON(f.z.history), []byte("file:///data/transfer/out/")) != 1 {
		t.Fatal("retained an extra unabridged answer")
	}
	f.confirm(body)
	if len(f.z.dispatch.notes) == 0 {
		t.Fatal("file mentioned only in Saved to line was lost")
	}
	f = hostCycle(t, f, true)
	f = hostCycle(t, f, false)
	for _, v := range turnsSnapshot(f) {
		if bytes.Contains(v, []byte("file:///data/transfer/out/")) {
			t.Fatal("ordinary export retained process text")
		}
	}
	n := f.send(peek, "notice")
	file, ok := n["attachment"].(*labFile)
	if n["to"] != "主控" || n["kind"] != "output" || !ok || file.Name != "日报.txt" || string(file.Data) != "verified data" {
		t.Fatal("wrong output or recipient")
	}
	observeAnswerFile(t, body, n)
	ack := zoneInput{Op: "ack", ID: n["id"].(string)}
	f.send(ack, "ack")
	f.restart()
	f.reject(ack)
	f.reject(peek)
}

func TestAnswerSourceScreenAndMissing(t *testing.T) {
	const name = "卡片.png"
	const uri = "file:///data/transfer/out/" + name
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	peek := zoneInput{Op: "dispatch-peek"}
	for _, mode := range []string{"generated", "duplicate", "missing", "group", "held", "unlinked"} {
		t.Run(mode, func(t *testing.T) {
			f := collectionStart(t, false)
			f.send(turnsRoster("主控", "乙方"), "roster")
			ask := collectionMsg("report")
			if mode == "group" {
				ask.Message.Title, ask.Message.Sender, ask.Message.Text = "项目组(3)", "张三", "@助手 确认任务"
			}
			id := f.send(ask, "forward")["id"].(string)
			if mode != "missing" {
				f.send(directoryPut(name, data.String()), "workspace-output")
			}
			if mode == "unlinked" {
				f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
			}
			if mode == "generated" {
				dispatchSend(f, id, false)
				dispatchFrame(f, id, "wait", "after", `{"ok":true,"result":{"wait":{"satisfied":true,"status":"running"}}}`)
				dispatchFrame(f, id, "after", "completed", `{"ok":true,"result":{"terminal":{"handle":"term_demo","source":"screen","tail":["› 确认任务","• 已完成","  Generated Image: └ synthetic Saved to: `+uri+`","─ Worked for 3s","› Ask Codex to do anything","90% context left"]}}}`)
			} else {
				answer := "已完成\nSaved to: " + uri
				if mode == "duplicate" {
					answer = "已完成 data/transfer/out/" + name + "\nSaved to: " + uri
				}
				if mode == "held" {
					answer = "已完成\nGenerated Image: └ 密码为四个汉字 Saved to: " + uri
				}
				f.send(zoneInput{Op: "act", ID: id, Answer: answer}, "completed")
			}
			body := f.send(peek, "outbox")
			if text := body["parts"].([]string)[0]; strings.Contains(text, uri) || strings.Contains(text, "四个汉字") || body["attachment"] != nil {
				t.Fatal("process text escaped into primary reply")
			}
			f.send(zoneInput{Op: "ack", ID: body["id"].(string)}, "ack")
			if mode == "held" {
				if len(listArchive(f, "held")) != 1 {
					t.Fatal("sensitive source was not held")
				}
				f.reject(zoneInput{Op: "checkpoint"})
			} else {
				f.restart()
			}
			if mode == "group" || mode == "held" || mode == "unlinked" {
				f.reject(peek)
				for _, n := range f.z.dispatch.notes {
					if n.attachment != nil {
						t.Fatal("staged an unauthorized file")
					}
				}
				return
			}
			n := f.send(peek, "notice")
			if n["kind"] != "output" || n["to"] != "主控" || n["request"] != id {
				t.Fatal("output was not bound to its own conversation")
			}
			if mode == "missing" {
				if text := n["parts"].([]string)[0]; n["attachment"] != nil || !strings.Contains(text, name) || !strings.Contains(text, "没有这个文件") || strings.Contains(text, "file://") {
					t.Fatal("missing path copied or staged instead of a missing-file notice")
				}
			} else if file, ok := n["attachment"].(*labFile); !ok || file.Name != name || !bytes.Equal(file.Data, data.Bytes()) {
				t.Fatalf("wrong synthetic file, decision %v", n["file"])
			}
			observeAnswerFile(t, body, n)
			f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
			f.reject(peek)
			other := dispatchMsg("other-claim", "/取 "+name)
			other.Message.Title = "乙方"
			if got := f.send(other, "reply"); got["attachment"] != nil || got["receipt"] != nil {
				t.Fatal("another contact received this file")
			}
		})
	}
}

// Captured before the revision-38 file hook. The former dispatcher displayed
// the same short reply, but it produced no pending file after the last ack.
func TestAnswerSourceV37History(t *testing.T) {
	peek := zoneInput{Op: "dispatch-peek"}
	events := []zoneInput{
		collectionMsg("report"), directoryPut("日报.txt", "verified data"),
		{Op: "act", ID: "req-000000000002", Answer: hiddenReport},
		peek, {Op: "peek"}, {Op: "ack", ID: "out-000000000003"},
	}
	hashes := []string{
		"77381e286fa961f00ceb105bf5851937d0f6b920c33c20d1fea7843eb5a2fb06",
		"6584a965893664c4ef58affdbf5b8cbdae835a73c9d1188befe63406764fa405",
		"0bb20721b0ed39052bf7dd351b07f45f25905b94955982555e1d57d1b20eb531",
		"3c32d931c2bfabdd7a8b7d9a2cde54087ec48da35a0c8407069ccc9f5712eaf9",
		"3c32d931c2bfabdd7a8b7d9a2cde54087ec48da35a0c8407069ccc9f5712eaf9",
		"e40218e7b078a9a5bc2ca508eb62da699c82a4557a8c878521f51bb26e6204cf",
	}
	h := &zoneHistory{Version: 1, Epoch: time.Unix(1700000000, 0).UTC()}
	for i, q := range events {
		digest, err := hex.DecodeString(hashes[i])
		if err != nil || len(digest) != 32 {
			t.Fatal("invalid historical fixture")
		}
		h.Events = append(h.Events, zoneRecord{Dispatch: true, Revision: 37, Request: q, Result: [32]byte(digest)})
	}
	old := nativeJSON(h.Events)
	f, err := replayConnectionHistory(t, h)
	if err != nil {
		t.Fatal(err)
	}
	f = hostCycle(t, f, true)
	f.reject(peek)
	if f.z.legacyV37 || !bytes.Equal(old, nativeJSON(f.z.history.Events)) {
		t.Fatal("old history changed or old behavior carried over into new actions")
	}
	id := f.send(collectionMsg("second"), "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Answer: hiddenReport}, "completed")
	f.confirm(f.send(peek, "outbox"))
	f = hostCycle(t, f, true)
	n := f.send(peek, "notice")
	if n["to"] != "主控" || n["attachment"].(*labFile).Name != "日报.txt" ||
		f.z.history.Events[len(events)].Revision != zoneRevision || !bytes.Equal(old, nativeJSON(f.z.history.Events[:len(events)])) {
		t.Fatal("lost revision boundary or new attachment")
	}
	f.z.history.Events[len(f.z.history.Events)-1].Revision = 37
	if _, err := replayConnectionHistory(t, f.z.history); err == nil {
		t.Fatal("accepted a downgrade after a revision-38 event")
	}
}

func answerSourceHint(t *testing.T) (*collectionFlow, row) {
	t.Helper()
	f := collectionStart(t, false)
	set := f.send(assistMessage("set", "/模型 PICKED"), "reply")
	id := f.send(assistMessage("ask", "任务"), "forward")["id"].(string)
	f.send(assistCommand(id, "Unknown model"), "assistant")
	confirmTextReply(f, set)
	peek := zoneInput{Op: "dispatch-peek"}
	f.confirm(f.send(peek, "outbox"))
	n := f.send(peek, "notice")
	if n["kind"] != "model-hint" || !strings.Contains(n["parts"].([]string)[0], "picked") {
		t.Fatal("missing model hint")
	}
	return f, n
}

func TestAnswerSourcePrivateModelHint(t *testing.T) {
	f, n := answerSourceHint(t)
	tree := turnsSnapshot(f)
	const key = nativeRoot + "sendq.json"
	items, err := nativeList[nativeReply](tree[key], 256)
	if err != nil || len(items) != 1 {
		t.Fatal("unexpected outbox")
	}
	if _, err := replayConnectionHistory(t, &zoneHistory{Version: 1, QueueClock: true, Epoch: f.z.now, SeedRevision: zoneRevision, Bridge: &bridgeSeed{Files: tree}}); err != nil {
		t.Fatalf("ordinary export cannot be loaded with kind=%q: %v", items[0].Kind, err)
	}
	if items[0].Kind != "" || bytes.Contains(tree[key], []byte(`"kind"`)) || items[0].Target == "" || items[0].To != "主控" {
		t.Fatal("model hint did not use original plain text format")
	}
	dir := nativeFresh(t, tree)
	export := filepath.Join(t.TempDir(), "reexport")
	var summary bytes.Buffer
	if err := transferBridge(t.Context(), "bridge-export", dir, export, &summary); err != nil {
		t.Fatal("ordinary export failed", err)
	}
	reopened, err := wxbridge.ReadBridgeTree(export)
	if err != nil || !bytes.Equal(tree[key], reopened[key]) || bytes.Contains(summary.Bytes(), []byte("picked")) {
		t.Fatal("ordinary export changed or disclosed the model hint")
	}
	cold := nativeStoreFlow(t, nativeFresh(t, reopened))
	peek := zoneInput{Op: "dispatch-peek"}
	for _, source := range []*collectionFlow{hostCycle(t, f, true), hostCycle(t, f, false), cold} {
		g := hostCycle(t, source, true)
		m := g.send(peek, "notice")
		if m["kind"] != "model-hint" || m["to"] != n["to"] || m["parts"].([]string)[0] != items[0].Text || bytes.Contains(turnsSnapshot(g)[key], []byte(`"kind"`)) {
			t.Fatal("lost model hint identity on restart")
		}
		bad := deliveryObservation(m, 0, wxbridge.ChatEvidence{Title: "其他会话"})
		expectDrain(g, bad, "retry", false, 0)
		g.restart()
		expectDrain(g, bad, "failed", true, 0)
		g.restart()
		saved := zoneInput{Op: "unsent", ID: bad.ID}
		got := g.send(saved, "unsent")
		if got["text"] != items[0].Text || got["to"] != "主控" || g.z.unsentCount() != 1 {
			t.Fatal("lost failed hint")
		}
		issue := deliveryIssue(g, "切不到这个对话")
		if source == cold {
			observeAnswerFailure(g, m, got, issue, &items[0])
		}
		g.send(zoneInput{Op: "ack", ID: issue["id"].(string)}, "ack")
		g.reject(peek)
		g.send(turnsRoster("乙方"), "roster")
		g.restart()
		g.reject(saved)
	}
}

func TestAnswerSourceHintIdentity(t *testing.T) {
	f, _ := answerSourceHint(t)
	const key = nativeRoot + "sendq.json"
	tree := turnsSnapshot(f)
	items, err := nativeList[nativeReply](tree[key], 256)
	if err != nil || len(items) != 1 {
		t.Fatal("unexpected outbox")
	}
	seed := func(tree wxbridge.BridgeTree, revision uint8) (*collectionFlow, error) {
		return replayConnectionHistory(t, &zoneHistory{Version: 1, Epoch: f.z.now, QueueClock: true, SeedRevision: revision, Bridge: &bridgeSeed{Files: tree}})
	}
	if _, err := seed(tree, 37); err == nil {
		t.Fatal("accepted a revision-38 hint index as a revision-37 seed")
	}
	for _, mode := range []string{"slot", "peer", "target", "group", "file", "kind", "notice", "orphan", "times", "no-index"} {
		t.Run(mode, func(t *testing.T) {
			cp := maps.Clone(tree)
			m, err := readNativeIndex(cp)
			if err != nil || len(m.ModelHints) != 1 {
				t.Fatal("missing hint identity")
			}
			item := items[0]
			h := m.ModelHints[item.ID]
			switch mode {
			case "slot":
				h.Slot = "absent"
			case "peer":
				h.Peer = "其他人"
			case "target":
				item.Target = "other"
			case "group":
				h.Peer, h.Slot, item.To = "项目组", "g1", "项目组"
			case "file":
				item.Path = "other.txt"
			case "kind":
				item.Kind = "model-hint"
			case "notice":
				item.Kind = "notice"
			case "orphan":
				m.ModelHints["unused"] = h
			case "times":
				item.Times = &nativeTimes{Queued: "1700000000"}
			}
			m.ModelHints[item.ID] = h
			if mode == "no-index" {
				m.ModelHints = nil
			}
			cp[key] = nativeJSON([]nativeReply{item})
			delete(cp, "snapshot.json")
			m.seal(cp)
			g, err := seed(cp, zoneRevision)
			if mode == "no-index" {
				if err != nil || g.send(zoneInput{Op: "dispatch-peek"}, "notice")["kind"] == "model-hint" {
					t.Fatal("inferred an internal model hint from user text")
				}
			} else if err == nil {
				t.Fatal("accepted conflicting hint identity")
			}
		})
	}
}

func TestAnswerSourceProgressFailure(t *testing.T) {
	for _, mode := range []string{"queued", "waiting", "group-waiting"} {
		t.Run(mode, func(t *testing.T) {
			kind := strings.TrimPrefix(mode, "group-")
			f := collectionStart(t, false)
			ask := collectionMsg("one")
			if mode == "group-waiting" {
				ask = zoneInput{Op: "message", Message: &wxbridge.Event{ID: "one", Title: "项目组(3)", Side: "L", Sender: "张三", Text: "@助手 进度"}}
			}
			id := f.send(ask, "forward")["id"].(string)
			peek := zoneInput{Op: "dispatch-peek"}
			first := f.send(peek, "notice")
			f.send(zoneInput{Op: "ack", ID: first["id"].(string)}, "ack")
			if kind == "queued" {
				f.send(collectionMsg("two"), "forward")
			} else {
				dispatchSend(f, id, false)
				f.send(zoneInput{Op: "advance", Seconds: 180}, "flushed")
				dispatchFrame(f, id, "wait", "wait", `{"ok":true,"result":{"wait":{"satisfied":false,"status":"running"}}}`)
			}
			f = hostCycle(t, f, true)
			if kind == "queued" {
				f = hostCycle(t, f, false)
			}
			n := f.send(peek, "notice")
			if n["to"] != "主控" || n["kind"] != kind {
				t.Fatal("missing progress")
			}
			bad := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "另一个对话"})
			expectDrain(f, bad, "retry", false, 0)
			f.restart()
			f.reject(zoneInput{Op: "unsent", ID: bad.ID})
			expectDrain(f, bad, "failed", true, 0)
			f.restart()
			f.reject(bad)
			saved := zoneInput{Op: "unsent", ID: bad.ID}
			got := f.send(saved, "unsent")
			if f.z.unsentCount() != 1 || got["to"] != "主控" || got["text"] != n["parts"].([]string)[0] {
				t.Fatalf("%s: two definite failures did not save progress text", kind)
			}
			issue := deliveryIssue(f, "切不到这个对话")
			observeAnswerFailure(f, n, got, issue, nil)
			if mode == "group-waiting" {
				changed, err := replayConnectionHistory(t, f.z.history)
				if err != nil {
					t.Fatal(err)
				}
				changed.send(controlRoster("乙方", "张三"), "roster")
				changed.restart()
				changed.reject(saved)
				changed.reject(peek)
				f.send(controlRoster("主控", "李四"), "roster")
			} else {
				f.send(turnsRoster("乙方"), "roster")
			}
			f.restart()
			f.reject(saved)
			if f.z.unsentCount() != 0 {
				t.Fatal("failed message remained accessible after revocation")
			}
		})
	}
}

func TestAnswerSourceProgressV37Retry(t *testing.T) {
	// A revision-37 native directory could already carry these private
	// preview labels. The first, nonterminal retry has the same receipt.
	const key = nativeRoot + "sendq.json"
	const text = "[codex] 排队中，前面还有 1 条"
	tree := nativeFailureSeed()
	tree[key] = nativeJSON([]nativeReply{{ID: "seed1", Kind: "queued", To: "主控", Target: "codex", Text: text}})
	old := &zoneHistory{Version: 1, QueueClock: true, Epoch: time.Unix(1700000000, 0).UTC(), SeedRevision: 37, Bridge: &bridgeSeed{Files: tree}}
	f, err := replayConnectionHistory(t, old)
	if err != nil {
		t.Fatal(err)
	}
	peek := zoneInput{Op: "dispatch-peek"}
	bad := deliveryObservation(f.send(peek, "notice"), 0, wxbridge.ChatEvidence{Title: "另一个会话"})
	expectDrain(f, bad, "retry", false, 0)
	for _, rec := range f.z.history.Events {
		rec.Revision = 37
		old.Events = append(old.Events, rec)
	}
	prefix := nativeJSON(old.Events)
	g, err := replayConnectionHistory(t, old)
	if err != nil {
		t.Fatal(err)
	}
	expectDrain(g, bad, "failed", true, 0)
	g = hostCycle(t, g, true)
	if g.z.history.Events[len(old.Events)].Revision != zoneRevision || !bytes.Equal(prefix, nativeJSON(g.z.history.Events[:len(old.Events)])) ||
		g.send(zoneInput{Op: "unsent", ID: bad.ID}, "unsent")["text"] != text || g.z.unsentCount() != 1 {
		t.Fatal("revision boundary lost during retry")
	}
	// Replaying the same observed failure as a completed old event must
	// leave the old exempt notice alone, even after a current checkpoint.
	end := g.z.history.Events[len(old.Events)]
	end.Revision = 37
	old.Events = append(old.Events, end)
	legacy, err := replayConnectionHistory(t, old)
	if err != nil {
		t.Fatal(err)
	}
	legacy.restart()
	legacy.reject(peek)
	if legacy.z.unsentCount() != 0 {
		t.Fatal("retroactively archived an old failed notice")
	}
}

func TestAnswerSourceProgressBoundaries(t *testing.T) {
	for _, kind := range []string{"queued", "waiting", "model-hint", "blocked", "retry", "notice", "ack"} {
		t.Run(kind, func(t *testing.T) {
			var f *collectionFlow
			if kind == "model-hint" {
				origin, _ := answerSourceHint(t)
				f = failureLoad(t, turnsSnapshot(origin))
			} else {
				tree := nativeFailureSeed()
				tree[nativeRoot+"sendq.json"] = nativeJSON([]nativeReply{{ID: "seed1", Kind: kind, Target: "codex", To: "主控", Text: "[codex] 排队中，前面还有 1 条"}})
				f = failureLoad(t, tree)
			}
			peek := zoneInput{Op: "dispatch-peek"}
			n := f.send(peek, "notice")
			if kind == "queued" || kind == "waiting" || kind == "model-hint" {
				noProof := wxbridge.ChatEvidence{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true}, {}}}
				expectDrain(f, deliveryObservation(n, 0, noProof), "unsure", true, 1500)
			} else {
				bad := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "其他会话"})
				expectDrain(f, bad, "retry", false, 0)
				expectDrain(f, bad, "failed", true, 0)
			}
			f.restart()
			f.reject(peek)
			if f.z.unsentCount() != 0 {
				t.Fatal("unexpected unsent archive")
			}
		})
	}
}
