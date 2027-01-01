package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

const groupWaitCaption = "[群「项目组」的 codex] 还在处理（已 3 分钟）"
const groupWaitKey = nativeRoot + "sendq.json"

func groupWaitingStart(t *testing.T, completed bool) (*collectionFlow, row) {
	t.Helper()
	return groupWaitingFor(t, "张三", completed)
}

func groupWaitingFor(t *testing.T, member string, completed bool) (*collectionFlow, row) {
	t.Helper()
	f := collectionStart(t, false)
	f.send(controlRoster("主控", "张三", "李四"), "roster")
	in := zoneInput{Op: "message", Message: &wxbridge.Event{ID: "waiting", Title: "项目组(3)", Side: "L", Sender: member, Text: "@助手 进度"}}
	id := f.send(in, "forward")["id"].(string)
	peek := zoneInput{Op: "dispatch-peek"}
	first := f.send(peek, "notice")
	if first["to"] != "项目组" || first["kind"] != "ack" {
		t.Fatal("wrong original acknowledgment")
	}
	f.send(zoneInput{Op: "ack", ID: first["id"].(string)}, "ack")
	if f.send(assistCommand(id, ""), "assistant")["next"] != "wait" {
		t.Fatal("fixture did not wait")
	}
	f.send(zoneInput{Op: "advance", Seconds: 180}, "flushed")
	if !slices.Contains(f.send(assistCommand(id, ""), "assistant")["signals"].([]string), "waiting") {
		t.Fatal("fixture did not produce a reminder")
	}
	n := f.send(peek, "notice")
	if n["kind"] != "waiting" || n["to"] != "主控" || n["parts"].([]string)[0] != groupWaitCaption {
		t.Fatal("wrong group reminder")
	}
	if completed {
		f.send(zoneInput{Op: "advance", Seconds: 10}, "flushed")
		f.send(assistCommand(id, "处理完成"), "assistant")
	}
	return f, n
}

func indexedWaiting(t *testing.T, tree wxbridge.BridgeTree) (*nativeIndex, []nativeReply, nativeGroupWaiting) {
	t.Helper()
	m, err := readNativeIndex(tree)
	if err != nil || len(m.GroupWaiting) != 1 {
		t.Fatal("missing waiting index")
	}
	items, err := nativeList[nativeReply](tree[groupWaitKey], 256)
	if err != nil || len(items) == 0 || items[0].ID == "" || !bytes.Equal(tree[groupWaitKey], nativeJSON(items)) ||
		items[0] != (nativeReply{ID: items[0].ID, To: "主控", Text: groupWaitCaption}) {
		t.Fatal("not an ordinary private outbox record")
	}
	w, ok := m.GroupWaiting[items[0].ID]
	if !ok || w.Minutes != 3 || w.Agent != "codex" || w.Peer != "项目组" || w.Self != "助手" || w.To != "主控" {
		t.Fatal("wrong indexed recipient")
	}
	return m, items, w
}

func TestGroupWaitingOrdinary(t *testing.T) {
	for _, mode := range []string{"bridge", "host", "completed"} {
		t.Run(mode, func(t *testing.T) {
			f, orig := groupWaitingStart(t, mode == "completed")
			// Only the pending reminder should distinguish these two exports.
			control, err := replayConnectionHistory(t, f.z.history)
			if err != nil {
				t.Fatal(err)
			}
			control.send(zoneInput{Op: "ack", ID: orig["id"].(string)}, "ack")
			turnsSnapshot(control)
			if _, err := control.z.hostFiles(false); err != nil {
				t.Fatal("control did not export", err)
			}
			var g *collectionFlow
			if mode == "host" {
				g = hostCycle(t, f, false)
			} else {
				tree := turnsSnapshot(f)
				_, _, w := indexedWaiting(t, tree)
				if w.Member != "张三" || (w.Request == "") != (mode == "completed") {
					t.Fatal("wrong source binding")
				}
				dir := nativeFresh(t, tree)
				export := filepath.Join(t.TempDir(), "group-waiting")
				var summary bytes.Buffer
				if err := transferBridge(t.Context(), "bridge-export", dir, export, &summary); err != nil || strings.Contains(summary.String(), "张三") {
					t.Fatal("repeat export failed or disclosed speaker", err)
				}
				copyTree, err := wxbridge.ReadBridgeTree(export)
				if err != nil || !bytes.Equal(tree[groupWaitKey], copyTree[groupWaitKey]) {
					t.Fatal("repeat export changed the queue")
				}
				_, _, repeated := indexedWaiting(t, copyTree)
				if repeated != w {
					t.Fatal("repeat export changed the identity")
				}
				g = nativeStoreFlow(t, nativeFresh(t, copyTree))
			}
			g = hostCycle(t, g, true)
			g = hostCycle(t, g, false)
			peek := zoneInput{Op: "dispatch-peek"}
			n := g.send(peek, "notice")
			if n["id"] == orig["id"] || n["kind"] != "waiting" || n["to"] != "主控" || n["parts"].([]string)[0] != groupWaitCaption ||
				n["attachment"] != nil || (n["request"] == "") != (mode == "completed") {
				t.Fatal("wrong restored group reminder")
			}
			g.reject(zoneInput{Op: "ack", ID: orig["id"].(string)})
			ack := zoneInput{Op: "ack", ID: n["id"].(string)}
			g.send(ack, "ack")
			g.restart()
			g.reject(ack)
			action := "notice"
			if mode != "completed" {
				g.reject(peek)
				final := g.send(assistCommand(n["request"].(string), "处理完成"), "assistant")
				if final["next"] != "completed" || slices.Contains(final["steps"].([]string), "send") {
					t.Fatal("resubmitted an accepted turn")
				}
				action = "outbox"
			}
			body := g.send(peek, action)
			if body["to"] != "项目组" || body["attachment"] != nil || body["parts"].([]string)[0] != "张三：处理完成" {
				t.Fatal("group answer took the admin route")
			}
			g.send(zoneInput{Op: "ack", ID: body["id"].(string)}, "ack")
			g.restart()
			g.reject(peek)
		})
	}
}

func TestGroupWaitingRevocation(t *testing.T) {
	origin, _ := groupWaitingStart(t, false)
	tree := turnsSnapshot(origin)
	peek := zoneInput{Op: "dispatch-peek"}
	for _, mode := range []string{"member", "primary", "member-failure", "primary-failure"} {
		t.Run(mode, func(t *testing.T) {
			f, err := replayConnectionHistory(t, &zoneHistory{Version: 1, Epoch: origin.z.now, QueueClock: true, SeedRevision: zoneRevision, Bridge: &bridgeSeed{Files: tree}})
			if err != nil {
				t.Fatal(err)
			}
			n := f.send(peek, "notice")
			bad := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "项目组(3)"})
			saved := zoneInput{Op: "unsent", ID: bad.ID}
			if strings.HasSuffix(mode, "-failure") {
				expectDrain(f, bad, "retry", false, 0)
				if _, err := f.z.nativeSnapshot(); err == nil {
					t.Fatal("dropped an unresolved first failure on cold export")
				}
				f = hostCycle(t, f, true)
				expectDrain(f, bad, "failed", true, 0)
				f = hostCycle(t, f, true)
				if got := f.send(saved, "unsent"); got["to"] != "主控" || got["text"] != groupWaitCaption || f.z.unsentCount() != 1 {
					t.Fatal("missing private archive")
				}
				n = deliveryIssue(f, "切不到这个对话")
				if _, err := f.z.nativeSnapshot(); err == nil {
					t.Fatal("migrated an unrelated cross-recipient failure notice")
				}
			}
			roster := controlRoster("主控", "李四")
			if strings.HasPrefix(mode, "primary") {
				// Keep the original primary as an ordinary contact.
				roster = turnsRoster("乙方", "主控")
			}
			f.send(roster, "roster")
			f.restart()
			f.reject(peek)
			f.reject(zoneInput{Op: "ack", ID: n["id"].(string)})
			f.reject(saved)
			f.send(controlRoster("主控", "张三", "李四"), "roster")
			f.restart()
			f.reject(peek)
			f.reject(saved)
			if f.z.unsentCount() != 0 || len(listArchive(f, "unsent")) != 0 {
				t.Fatal("withdrawn archive returned after restoring a grant")
			}
		})
	}
}

func TestGroupWaitingInvalidBindings(t *testing.T) {
	f, _ := groupWaitingStart(t, false)
	tree := turnsSnapshot(f)
	for _, mode := range []string{"no-index", "missing", "unused", "slot", "to-slot", "self", "member", "group", "route", "work", "agent", "request", "minutes", "caption", "target", "kind", "times", "to", "path", "alias", "binding", "id"} {
		t.Run(mode, func(t *testing.T) {
			cp := maps.Clone(tree)
			m, items, w := indexedWaiting(t, cp)
			id := items[0].ID
			switch mode {
			case "slot":
				w.Slot = "g2"
			case "to-slot":
				w.ToSlot = "wrong"
			case "self":
				w.Self = "另一个小号"
			case "member":
				w.Member = "李四"
			case "group":
				w.Peer = "其他群"
			case "route":
				w.Comm = "other"
			case "work":
				w.Work = "other"
			case "agent":
				w.Agent = "claude"
			case "request":
				w.Request = "different"
			case "minutes":
				w.Minutes = 4
			case "caption":
				items[0].Text = "其他内容"
			case "target":
				items[0].Target = "codex"
			case "kind":
				items[0].Kind = "notice"
			case "times":
				items[0].Times = &nativeTimes{Queued: "1700000000"}
			case "to":
				items[0].To = "项目组"
			case "path":
				items[0].Path = "alternate.txt"
			case "alias":
				m.Confirmations = map[string]nativeConfirmation{id: {}}
			case "id":
				items[0].ID = "abcdef123456"
			}
			// Recompute the outer checksums and binding. The underlying
			// recipient, active queue and exact record shape must still agree.
			w.Binding = w.checksum(items[0])
			if mode == "binding" {
				w.Binding = ""
			}
			m.GroupWaiting[id] = w
			if mode == "missing" {
				m.GroupWaiting = nil
			}
			if mode == "unused" {
				m.GroupWaiting["unused"] = w
			}
			cp[groupWaitKey] = nativeJSON(items)
			delete(cp, "snapshot.json")
			if mode != "no-index" {
				m.seal(cp)
			}
			h := &zoneHistory{Version: 1, Epoch: f.z.now, QueueClock: true, SeedRevision: zoneRevision, Bridge: &bridgeSeed{Files: cp}}
			if _, err := replayConnectionHistory(t, h); err == nil {
				t.Fatal("accepted an invalid binding")
			}
		})
	}
}

func TestGroupWaitingSameTextDifferentMember(t *testing.T) {
	a, _ := groupWaitingFor(t, "张三", true)
	b, _ := groupWaitingFor(t, "李四", true)
	x, y := turnsSnapshot(a), turnsSnapshot(b)
	m, items, w := indexedWaiting(t, x)
	_, others, v := indexedWaiting(t, y)
	if items[0].Text != others[0].Text || items[0].ID[:6] == others[0].ID[:6] || w.Member == v.Member || w.Request != "" || v.Request != "" {
		t.Fatal("different speakers share an identity")
	}
	v.Binding = v.checksum(items[0])
	m.GroupWaiting[items[0].ID] = v
	delete(x, "snapshot.json")
	m.seal(x)
	if _, err := replayConnectionHistory(t, &zoneHistory{Version: 1, Epoch: a.z.now, QueueClock: true, SeedRevision: zoneRevision, Bridge: &bridgeSeed{Files: x}}); err == nil {
		t.Fatal("reassigned a completed turn's waiting notice by swapping the index")
	}
}

func TestGroupWaitingV38Replay(t *testing.T) {
	// Synthetic v38 receipts have the same result fields. A cross-contact
	// pending note formerly forced the complete backup onto replay only.
	f, n := groupWaitingStart(t, false)
	h := f.z.history
	for i := range h.Events {
		h.Events[i].Revision = 38
	}
	prefix := nativeJSON(h.Events)
	old, err := replayConnectionHistory(t, h)
	if err != nil {
		t.Fatal(err)
	}
	old = hostCycle(t, old, true)
	if old.z.legacyV38 || !bytes.Equal(prefix, nativeJSON(old.z.history.Events)) {
		t.Fatal("changed historical receipts or leaked the old rule into live operations")
	}
	tree := turnsSnapshot(old)
	_, _, w := indexedWaiting(t, tree)
	if w.Member != "张三" {
		t.Fatal("lost the replayed member")
	}
	if _, err := replayConnectionHistory(t, &zoneHistory{Version: 1, Epoch: old.z.now, QueueClock: true, SeedRevision: 38, Bridge: &bridgeSeed{Files: tree}}); err == nil {
		t.Fatal("accepted a v39 binding in a v38 seed")
	}
	old.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	old.restart()
	old.reject(zoneInput{Op: "dispatch-peek"})
	if !bytes.Equal(prefix, nativeJSON(old.z.history.Events[:len(h.Events)])) || old.z.history.Events[len(h.Events)].Revision != zoneRevision {
		t.Fatal("lost the v38 history after confirming a reminder")
	}
	old.send(zoneInput{Op: "advance", Seconds: 1}, "flushed")
	old.z.history.Events[len(old.z.history.Events)-1].Revision = 38
	if _, err := replayConnectionHistory(t, old.z.history); err == nil {
		t.Fatal("accepted downgrade after v39")
	}
}

func TestGroupWaitingUnindexedText(t *testing.T) {
	f, _ := groupWaitingStart(t, false)
	for _, mode := range []string{"native", "new-reserved", "legacy-reserved"} {
		t.Run(mode, func(t *testing.T) {
			item := nativeReply{ID: "abcdef123456", To: "主控", Text: groupWaitCaption}
			if mode != "native" {
				item.ID = strings.Repeat("a", 24) + groupWaitingMarker + "prior"
			}
			tree := wxbridge.BridgeTree{nativeControl: []byte(f.z.roster), groupWaitKey: nativeJSON([]nativeReply{item})}
			h := &zoneHistory{Version: 1, QueueClock: true, Epoch: f.z.now, SeedRevision: zoneRevision, Bridge: &bridgeSeed{Files: tree}}
			if mode == "legacy-reserved" {
				h.SeedRevision = 38
			}
			g, err := replayConnectionHistory(t, h)
			if mode == "new-reserved" {
				if err == nil {
					t.Fatal("missing group index accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			g = hostCycle(t, g, true)
			n := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
			if n["kind"] != "notice" || n["to"] != "主控" || g.z.dispatch.notes[0].member != "" || g.z.dispatch.notes[0].peer != "主控" {
				t.Fatal("inferred a group or speaker from a private message")
			}
			if mode == "legacy-reserved" {
				if _, err := g.z.nativeSnapshot(); err == nil {
					t.Fatal("emitted an ambiguous reserved ID as a current ordinary export")
				}
			}
		})
	}
}

func TestGroupWaitingHostIndex(t *testing.T) {
	f, _ := groupWaitingStart(t, false)
	tree, err := f.z.hostFiles(false)
	if err != nil {
		t.Fatal(err)
	}
	key := hostRouteIndex(f.z.comm)
	for _, mode := range []string{"missing", "stripped", "member"} {
		t.Run(mode, func(t *testing.T) {
			cp := maps.Clone(tree)
			host, err := checkHostFiles(cp)
			var m nativeIndex
			if err != nil || json.Unmarshal(cp[key], &m) != nil || len(m.GroupWaiting) != 1 {
				t.Fatal("missing original route index")
			}
			if mode == "missing" {
				delete(cp, key)
				delete(host.Hashes, key)
			} else {
				for id, w := range m.GroupWaiting {
					w.Member = "李四"
					m.GroupWaiting[id] = w
				}
				if mode == "stripped" {
					m.GroupWaiting = nil
				}
				cp[key] = nativeJSON(m)
				host.Hashes[key] = digestFile(cp[key])
			}
			cp[wxbridge.HostIndexFile] = nativeJSON(host)
			if !host.matches(cp) {
				t.Fatal("test left the outer digest invalid")
			}
			if z, err := readHostSnapshot(t.Context(), cp); err == nil {
				z.close()
				t.Fatal("host accepted a missing or conflicting route index")
			}
		})
	}
}
