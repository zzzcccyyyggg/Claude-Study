package main

import (
	"bytes"
	"maps"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

func groupPromptFixture(t *testing.T, reason string, completed bool) (*collectionFlow, row) {
	t.Helper()
	f := collectionStart(t, false)
	f.send(controlRoster("主控", "张三", "李四"), "roster")
	q := zoneInput{Op: "message", Message: &wxbridge.Event{ID: "prompt", Title: "项目组(3)", Side: "L", Sender: "张三", Text: "@助手 进度"}}
	id := f.send(q, "forward")["id"].(string)
	peek := zoneInput{Op: "dispatch-peek"}
	first := f.send(peek, "notice")
	f.send(zoneInput{Op: "ack", ID: first["id"].(string)}, "ack")
	a := assistCommand(id, "")
	a.Assistant.Blocked = reason
	f.send(a, "assistant")
	n := f.send(peek, "notice")
	if n["kind"] != "blocked" || n["to"] != "主控" {
		t.Fatal("wrong prompt", n)
	}
	if completed {
		f.send(zoneInput{Op: "advance", Seconds: 10}, "flushed")
		f.send(assistCommand(id, "处理完成"), "assistant")
	}
	return f, n
}

func privateRecoveryFixture(t *testing.T, keep bool) (*collectionFlow, row) {
	t.Helper()
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Environments: []string{}}})
	f.send(commandPeer("offline", "乙方", "合成请求"), "reply")
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["kind"] != "not-ready" || n["to"] != "乙方" {
		t.Fatal("wrong offline reply", n)
	}
	if _, err := f.z.nativeSnapshot(); err == nil {
		t.Fatal("exported during disconnect")
	}
	if !keep {
		f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	}
	f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{}, ElapsedMS: 30000})
	if _, err := f.z.nativeSnapshot(); err == nil {
		t.Fatal("exported before restart")
	}
	f.tick(bridgeTickInput{})
	return f, n
}

func TestRecoveryHintGroup(t *testing.T) {
	reasons := map[string]string{
		"agent-approval-prompt":     "在问要不要批准执行命令或改文件",
		"agent-interactive-prompt":  "在等你在终端里选一个选项",
		"agent-trust-workspace":     "在问要不要信任这个目录",
		"agent-update-prompt":       "在问要不要更新版本",
		"agent-cwd-prompt":          "在问要不要换工作目录",
		"agent-hooks-review-prompt": "在等你审一下 hooks",
	}
	for reason, label := range reasons {
		t.Run(reason, func(t *testing.T) {
			completed := reason == "agent-cwd-prompt"
			f, old := groupPromptFixture(t, reason, completed)
			text := "[群「项目组」的 codex] 智能体停住了：" + label + "。要你在 Orca 里它的终端上处理，或者发 /停 项目组 打断；处理完以后答复会自动发回来"
			tree := turnsSnapshot(f)
			m, items := recoveryHintIndex(t, tree)
			first := items[0]
			w := m.GroupWaiting[first.ID]
			if first != (nativeReply{ID: first.ID, To: "主控", Text: text}) || w.Blocked != reason || w.Minutes != 0 ||
				w.Peer != "项目组" || w.Agent != "codex" || w.Self != "助手" || w.Member != "张三" || w.To != "主控" ||
				(w.Request == "") != completed || len(m.GroupWaiting) != 1 || !groupWaitingID(first.ID) {
				t.Fatal("wrong group prompt or owner")
			}
			g := nativeStoreFlow(t, nativeFresh(t, tree))
			if reason == "agent-approval-prompt" || completed {
				g = hostCycle(t, g, false)
				g = hostCycle(t, g, true)
				g.restart()
				if !bytes.Equal(tree[groupWaitKey], turnsSnapshot(g)[groupWaitKey]) {
					t.Fatal("migration changed pending prompt or answer")
				}
			}
			peek := zoneInput{Op: "dispatch-peek"}
			n := g.send(peek, "notice")
			if n["kind"] != "blocked" || n["to"] != "主控" || !slices.Equal(n["parts"].([]string), []string{text}) ||
				(n["request"] == "") != completed || n["attachment"] != nil {
				t.Fatal(n)
			}
			g.reject(zoneInput{Op: "ack", ID: old["id"].(string)})
			ack := zoneInput{Op: "ack", ID: n["id"].(string)}
			g.send(ack, "ack")
			g.reject(ack)
			action := "notice"
			if !completed {
				g.reject(peek)
				done := g.send(assistCommand(n["request"].(string), "处理完成"), "assistant")
				if done["next"] != "completed" || slices.Contains(done["steps"].([]string), "send") {
					t.Fatal("resubmitted pending turn", done)
				}
				action = "outbox"
			}
			answer := g.send(peek, action)
			if answer["to"] != "项目组" || !slices.Equal(answer["parts"].([]string), []string{"张三：处理完成"}) {
				t.Fatal("wrong group answer", answer)
			}
			g.send(zoneInput{Op: "ack", ID: answer["id"].(string)}, "ack")
			g.restart()
			g.reject(peek)
		})
	}
}

func TestRecoveryHintPrivate(t *testing.T) {
	for _, mode := range []string{"both", "connected", "resume"} {
		t.Run(mode, func(t *testing.T) {
			var f *collectionFlow
			var want []string
			to := "乙方"
			if mode == "resume" {
				to = "主控"
				f = collectionStart(t, false)
				f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Environments: []string{}}})
				f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "mode")
				f.send(dispatchMsg("resume", "/继续"), "reply")
				f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{}, ElapsedMS: 30000})
				f.tick(bridgeTickInput{})
				want = []string{"已恢复。不过微信桥还没连上工作区，发的话转不过去：" + wxbridge.ConnectionText("no-orca")}
			} else {
				f, _ = privateRecoveryFixture(t, mode == "both")
				if mode == "both" {
					want = append(want, "微信桥还没连上工作区，这条没有转过去："+wxbridge.ConnectionText("no-orca"))
				}
				want = append(want, "微信桥已经连上工作区，可以发了。没连上那段时间发的话没有转过去，要的话请重发")
			}
			peek := zoneInput{Op: "dispatch-peek"}
			old := f.send(peek, "notice")
			f.restart()
			tree := turnsSnapshot(f)
			m, items := recoveryHintIndex(t, tree)
			if len(items) != len(want) || len(m.Replies) != len(want) {
				t.Fatal("wrong number of pending private texts")
			}
			backup := hostCycle(t, f, true)
			if !bytes.Equal(tree[groupWaitKey], turnsSnapshot(backup)[groupWaitKey]) {
				t.Fatal("backup changed pre-import queue")
			}
			g := nativeStoreFlow(t, nativeFresh(t, tree))
			g = hostCycle(t, g, false)
			g = hostCycle(t, g, true)
			g.restart()
			if !bytes.Equal(tree[groupWaitKey], turnsSnapshot(g)[groupWaitKey]) {
				t.Fatal("lost queue order or text")
			}
			for i, text := range want {
				item := items[i]
				n := g.send(peek, "notice")
				c := m.Replies[item.ID].Connection
				if item != (nativeReply{ID: item.ID, To: to, Text: text}) || !connectionTextID(item.ID) ||
					c == nil || c.Resume != (mode == "resume") || (c.Kind == "connected") != (text == privateConnectedText) ||
					n["to"] != to || n["kind"] != c.Kind || n["request"] != "" || n["attachment"] != nil ||
					!slices.Equal(n["parts"].([]string), []string{text}) {
					t.Fatal("wrong private delivery", n)
				}
				g.reject(zoneInput{Op: "ack", ID: old["id"].(string)})
				ack := zoneInput{Op: "ack", ID: n["id"].(string)}
				g.send(ack, "ack")
				g.restart()
				g.reject(ack)
			}
			g.reject(peek)
		})
	}
}

func recoveryHintIndex(t *testing.T, tree wxbridge.BridgeTree) (*nativeIndex, []nativeReply) {
	t.Helper()
	m, err := readNativeIndex(tree)
	if err != nil {
		t.Fatal("missing index", err)
	}
	items, err := nativeList[nativeReply](tree[groupWaitKey], 256)
	if err != nil || len(items) == 0 || !bytes.Equal(nativeJSON(items), tree[groupWaitKey]) {
		t.Fatal("no ordinary sendq rows", err)
	}
	return m, items
}

func recoveryHintHistory(f *collectionFlow, tree wxbridge.BridgeTree) *zoneHistory {
	return &zoneHistory{Version: 1, Epoch: f.z.now, QueueClock: true, SeedRevision: zoneRevision, Bridge: &bridgeSeed{Files: tree}}
}

func TestRecoveryHintBinding(t *testing.T) {
	for _, group := range []bool{true, false} {
		family := "private"
		var f *collectionFlow
		if group {
			family = "group"
			f, _ = groupPromptFixture(t, "agent-approval-prompt", false)
		} else {
			f, _ = privateRecoveryFixture(t, true)
		}
		tree := turnsSnapshot(f)
		for _, fault := range []string{"no-index", "removed", "reason", "kind", "to", "slot", "text", "request-or-subject", "lost-slots", "old-revision"} {
			t.Run(family+"/"+fault, func(t *testing.T) {
				cp := maps.Clone(tree)
				m, items := recoveryHintIndex(t, cp)
				h := recoveryHintHistory(f, cp)
				item := &items[0]
				id := item.ID
				w, c := m.GroupWaiting[id], m.Replies[id]
				switch fault {
				case "reason":
					if group {
						w.Blocked = "agent-cwd-prompt"
					} else {
						c.Connection.Why = "bad-targets"
					}
				case "kind":
					item.Kind = "notice"
				case "to":
					item.To = "项目组"
				case "slot":
					w.ToSlot, c.Slot = "8", "8"
				case "text":
					item.Text += "修改"
				case "request-or-subject":
					w.Request, c.SubjectSlot = "other", "g1"
				case "lost-slots":
					delete(cp, nativeRoot+"peers.json")
				case "old-revision":
					h.SeedRevision = 43
				}
				if group {
					w.Binding = w.checksum(*item)
					m.GroupWaiting[id] = w
				} else {
					c.SHA256 = c.digest(*item)
					m.Replies[id] = c
				}
				if fault == "removed" {
					delete(m.GroupWaiting, id)
					delete(m.Replies, id)
				}
				cp[groupWaitKey] = nativeJSON(items)
				delete(cp, "snapshot.json")
				if fault != "no-index" {
					m.seal(cp)
				}
				if _, err := replayConnectionHistory(t, h); err == nil {
					t.Fatal("invalid route was accepted")
				}
			})
		}
	}
}

func TestRecoveryHintRevocation(t *testing.T) {
	for _, change := range []string{"member", "primary", "contact", "member-failure", "primary-failure", "contact-failure"} {
		t.Run(change, func(t *testing.T) {
			var f *collectionFlow
			roster, restored := controlRoster("主控", "李四"), controlRoster("主控", "张三", "李四")
			if strings.HasPrefix(change, "contact") {
				f, _ = privateRecoveryFixture(t, false)
				roster, restored = turnsRoster("主控"), turnsRoster("主控", "乙方")
			} else {
				f, _ = groupPromptFixture(t, "agent-approval-prompt", false)
				if strings.HasPrefix(change, "primary") {
					roster = turnsRoster("乙方", "主控")
				}
			}
			g, err := replayConnectionHistory(t, recoveryHintHistory(f, turnsSnapshot(f)))
			if err != nil {
				t.Fatal(err)
			}
			peek := zoneInput{Op: "dispatch-peek"}
			n := g.send(peek, "notice")
			bad := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "项目组(3)"})
			saved := zoneInput{Op: "unsent", ID: bad.ID}
			if strings.HasSuffix(change, "-failure") {
				expectDrain(g, bad, "retry", false, 0)
				if _, err := g.z.nativeSnapshot(); err == nil {
					t.Fatal("export lost retry")
				}
				g = hostCycle(t, g, true)
				expectDrain(g, bad, "failed", true, 0)
				g = hostCycle(t, g, true)
				if got := g.send(saved, "unsent"); got["to"] != n["to"] || got["text"] != n["parts"].([]string)[0] || g.z.unsentCount() != 1 {
					t.Fatal("missing archive", got)
				}
				to := n["to"]
				n = g.send(peek, "notice")
				if n["kind"] != "delivery-issue" || n["to"] != to || !strings.Contains(n["parts"].([]string)[0], "unsent/") {
					t.Fatal("wrong follow-up", n)
				}
				if _, err := g.z.nativeSnapshot(); err == nil {
					t.Fatal("detached unsent reference")
				}
			}
			g.send(roster, "roster")
			g.restart()
			g.reject(peek)
			g.reject(zoneInput{Op: "ack", ID: n["id"].(string)})
			g.reject(saved)
			g.send(restored, "roster")
			g.restart()
			g.reject(peek)
			g.reject(saved)
			if len(listArchive(g, "unsent")) != 0 {
				t.Fatal("revoked archive resurfaced")
			}
		})
	}
}

func TestRecoveryHintOldFailure(t *testing.T) {
	for _, family := range []string{"group", "offline", "reconnected"} {
		t.Run(family, func(t *testing.T) {
			var origin *collectionFlow
			if family == "group" {
				origin, _ = groupPromptFixture(t, "agent-approval-prompt", false)
			} else {
				origin, _ = privateRecoveryFixture(t, family == "offline")
			}
			if family == "reconnected" {
				// Consume the first-visit baseline before supplying a receipt.
				for _, title := range []string{"主控", "乙方", "项目组(3)"} {
					origin.view(title, "合成前文")
				}
			}
			peek := zoneInput{Op: "dispatch-peek"}
			n := origin.send(peek, "notice")
			bad := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "另一个会话"})
			saved := zoneInput{Op: "unsent", ID: bad.ID}
			origin.z.legacyRecoveryFailure = true
			expectDrain(origin, bad, "retry", false, 0)
			oldPrefix := nativeJSON(origin.z.history.Events)
			cut := len(origin.z.history.Events)
			// A notification already exhausted in the old version must
			// never be archived or followed up as if it had just failed.
			newRun, err := replayConnectionHistory(t, origin.z.history)
			if err != nil {
				t.Fatal(err)
			}
			expectDrain(origin, bad, "failed", true, 0)
			completed := nativeJSON(origin.z.history.Events)
			origin.restart()
			origin.reject(saved)
			if bytes.Contains(completed, []byte("RecoveryFailure")) || !bytes.Equal(completed, nativeJSON(origin.z.history.Events)) ||
				origin.z.unsentCount() != 0 || origin.z.legacyRecoveryFailure {
				t.Fatal("upgraded an exhausted old receipt")
			}
			if family == "offline" {
				if origin.send(peek, "notice")["kind"] != "connected" {
					t.Fatal("wrong remaining private message")
				}
			} else {
				origin.reject(peek)
			}
			// A fresh second attempt after reopening is a new operation.
			if family == "reconnected" {
				tick := newRun.tick(bridgeTickInput{Receipt: &bridgeReceipt{ID: bad.ID, Evidence: bad.Delivery[0]}})
				if got, ok := tick["delivery"].(row); !ok || got["status"] != "failed" {
					t.Fatal(tick)
				}
			} else {
				expectDrain(newRun, bad, "failed", true, 0)
			}
			newRun.restart()
			h := newRun.z.history
			if len(h.Events) != cut+1 || !h.Events[cut].RecoveryFailure || !bytes.Equal(oldPrefix, nativeJSON(h.Events[:cut])) {
				t.Fatal("rewrote old records or lost failure marker")
			}
			if got := newRun.send(saved, "unsent"); got["text"] != n["parts"].([]string)[0] || got["to"] != n["to"] {
				t.Fatal("new failure lost text or recipient", got)
			}
			for _, fault := range []string{"deleted", "wrong-op", "old", "retry"} {
				copyHistory := *h
				copyHistory.Events = slices.Clone(h.Events)
				switch fault {
				case "deleted":
					copyHistory.Events[cut].RecoveryFailure = false
				case "wrong-op":
					copyHistory.Events[0].RecoveryFailure = true
				case "retry":
					copyHistory.Events[cut-1].RecoveryFailure = true
				case "old":
					for i := range copyHistory.Events {
						copyHistory.Events[i].Revision = 43
					}
				}
				if _, err := replayConnectionHistory(t, &copyHistory); err == nil {
					t.Fatal("accepted bad marker", fault)
				}
			}
			if family == "offline" {
				next := newRun.send(peek, "notice")
				if next["kind"] != "connected" {
					t.Fatal("lost second notification")
				}
				newRun.send(zoneInput{Op: "ack", ID: next["id"].(string)}, "ack")
			}
			issue := newRun.send(peek, "notice")
			if issue["kind"] != "delivery-issue" || issue["to"] != n["to"] {
				t.Fatal(issue)
			}
			second := deliveryObservation(issue, 0, wxbridge.ChatEvidence{Title: "另一个会话"})
			expectDrain(newRun, second, "retry", false, 0)
			expectDrain(newRun, second, "failed", true, 0)
			newRun.restart()
			newRun.reject(peek)
			if newRun.z.unsentCount() != 1 || bytes.Count(nativeJSON(newRun.z.history.Events), []byte("RecoveryFailure")) != 1 {
				t.Fatal("follow-up notice recursively archived")
			}
		})
	}
}

func TestRecoveryHintUncertain(t *testing.T) {
	for _, family := range []string{"group", "connection"} {
		t.Run(family, func(t *testing.T) {
			var f *collectionFlow
			if family == "group" {
				f, _ = groupPromptFixture(t, "agent-hooks-review-prompt", false)
			} else {
				f, _ = privateRecoveryFixture(t, false)
			}
			peek := zoneInput{Op: "dispatch-peek"}
			n := f.send(peek, "notice")
			unknown := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: n["to"].(string), Checks: []wxbridge.ChatCheck{{Changed: true}, {}}})
			expectDrain(f, unknown, "unsure", true, 1500)
			f.restart()
			f.reject(unknown)
			f.reject(peek)
			f.reject(zoneInput{Op: "unsent", ID: unknown.ID})
			if bytes.Contains(nativeJSON(f.z.history.Events), []byte("RecoveryFailure")) {
				t.Fatal("uncertain result was counted as a failure")
			}
		})
	}
}

func TestRecoveryHintScope(t *testing.T) {
	other, _ := groupPromptFixture(t, "agent-unlisted-prompt", false)
	if _, err := other.z.nativeSnapshot(); err == nil {
		t.Fatal("exported an unknown assistant label")
	}
	group, _ := groupPromptFixture(t, "agent-approval-prompt", false)
	group.z.dispatch.notes[0].blockedPrompt = ""
	if _, err := group.z.nativeSnapshot(); err == nil {
		t.Fatal("inferred a terminal prompt from its caption")
	}
	f, _ := privateRecoveryFixture(t, true)
	project := func() wxbridge.BridgeTree {
		t.Helper()
		tree, err := f.z.routeSnapshot(true, true, true)
		if err != nil {
			t.Fatal(err)
		}
		return tree
	}
	backup := project()
	for i := range f.z.dispatch.notes {
		f.z.dispatch.notes[i].connectionText = nil
	}
	if !maps.EqualFunc(backup, project(), bytes.Equal) {
		t.Fatal("changed pre-migration backup projection")
	}
	// A legacy generic projection has no proof that these were real
	// connection observations. It must still be refused on load.
	if tree, err := f.z.nativeSnapshot(); err == nil {
		if _, err := replayConnectionHistory(t, recoveryHintHistory(f, tree)); err == nil {
			t.Fatal("inferred private text from an unbound row")
		}
	}
}
