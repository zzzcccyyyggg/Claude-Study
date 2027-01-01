package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

func groupHintRoster(model, effort, primary string, members ...string) zoneInput {
	contacts := []row{{"name": primary}}
	if primary != "主控" {
		contacts = append(contacts, row{"name": "主控"})
	}
	return zoneInput{Op: "roster", Roster: nativeJSON(row{"contacts": contacts, "groups": []row{{"name": "项目组", "self": "助手", "members": members, "agent": "codex", "model": model, "effort": effort}}})}
}

func groupHintMessage(speaker string) zoneInput {
	return zoneInput{Op: "message", Message: &wxbridge.Event{ID: "test-1", Title: "项目组(3)", Sender: speaker, Side: "L", Text: "@助手 确认任务"}}
}
func groupHintStart(t *testing.T, speaker string) (*collectionFlow, row) {
	t.Helper()
	f := collectionStart(t, false)
	f.send(groupHintRoster("picked", "high", "主控", "张三", "李四"), "roster")
	id := f.send(groupHintMessage(speaker), "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Answer: "Unknown model"}, "completed")
	peek := zoneInput{Op: "dispatch-peek"}
	body := f.send(peek, "outbox")
	if body["to"] != "项目组" || body["parts"].([]string)[0] != speaker+"：Unknown model" {
		t.Fatal(body)
	}
	f.send(zoneInput{Op: "ack", ID: body["id"].(string)}, "ack")
	n := f.send(peek, "notice")
	if n["kind"] != "model-hint" || n["to"] != "主控" || !strings.Contains(n["parts"].([]string)[0], "[群「项目组」的 codex] 智能体说模型「picked」") {
		t.Fatal(n)
	}
	return f, n
}

func indexedGroupHint(t *testing.T, tree wxbridge.BridgeTree) (*nativeIndex, nativeReply, nativeGroupHint) {
	t.Helper()
	m, err := readNativeIndex(tree)
	if err != nil || len(m.GroupHints) != 1 || len(m.ModelHints) != 0 || len(m.GroupWaiting) != 0 {
		t.Fatal("wrong offline index", err)
	}
	items, err := nativeList[nativeReply](tree[groupWaitKey], 256)
	if err != nil || len(items) != 1 || !bytes.Equal(tree[groupWaitKey], nativeJSON(items)) {
		t.Fatal("wrong native queue", err)
	}
	item := items[0]
	h, ok := m.GroupHints[item.ID]
	if !ok || item != (nativeReply{ID: item.ID, To: "主控", Text: item.Text}) || !groupHintID(item.ID) ||
		h.To != item.To || h.Peer != "项目组" || h.Member == "" || h.Self != "助手" || h.Agent != "codex" ||
		h.Choice != (wxbridge.ModelChoice{Agent: "codex", Model: "picked", Effort: "high"}) || h.Binding != h.checksum(item) {
		t.Fatal("wrong model, member or queue fields")
	}
	return m, item, h
}

func TestGroupHintFailure(t *testing.T) {
	f, n := groupHintStart(t, "张三")
	_, wire, h := indexedGroupHint(t, turnsSnapshot(f))
	if h.Member != "张三" || wire.Text != n["parts"].([]string)[0] {
		t.Fatal("different speaker or text on export")
	}
	wrong := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "其他会话"})
	saved := zoneInput{Op: "unsent", ID: wrong.ID}
	expectDrain(f, wrong, "retry", false, 0)
	f.reject(saved)
	f.reject(zoneInput{Op: "ack", ID: wrong.ID})
	if _, err := f.z.nativeSnapshot(); err == nil {
		t.Fatal("lost the in-progress retry on cold export")
	}
	f = hostCycle(t, f, true)
	expectDrain(f, wrong, "failed", true, 0)
	f.restart()
	f.reject(wrong)
	got := f.send(saved, "unsent")
	if got["to"] != "主控" || got["text"] != wire.Text || f.z.unsentCount() != 1 || len(f.z.dispatch.notes) != 1 {
		t.Fatal("wrong archive or duplicate notice")
	}
	issue := deliveryIssue(f, "切不到这个对话")
	if text := issue["parts"].([]string)[0]; strings.Contains(text, "picked") || strings.Contains(text, "项目组") || !strings.Contains(text, "unsent/") {
		t.Fatal("wrong issue body", text)
	}
	observeAnswerFailure(f, n, got, issue, &wire)
	bad := deliveryObservation(issue, 0, wxbridge.ChatEvidence{Title: "项目组(3)"})
	expectDrain(f, bad, "retry", false, 0)
	f.restart()
	expectDrain(f, bad, "failed", true, 0)
	f.reject(bad)
	f.reject(zoneInput{Op: "dispatch-peek"})
	if f.z.unsentCount() != 1 {
		t.Fatal("recursive failure")
	}
}

func TestGroupHintBeforeAnswerAck(t *testing.T) {
	f, _ := groupHintStart(t, "张三")
	history := *f.z.history
	history.Events = history.Events[:3]
	before, err := replayConnectionHistory(t, &history)
	if err != nil {
		t.Fatal(err)
	}
	g := hostCycle(t, failureLoad(t, turnsSnapshot(before)), false)
	peek := zoneInput{Op: "dispatch-peek"}
	for _, want := range []struct{ to, start string }{
		{"项目组", "张三：Unknown model"},
		{"主控", "[群「项目组」的 codex] 智能体说模型「picked」"},
	} {
		n := g.send(peek, "notice")
		if n["to"] != want.to || !strings.HasPrefix(n["parts"].([]string)[0], want.start) {
			t.Fatal("queue order changed", n)
		}
		ack := zoneInput{Op: "ack", ID: n["id"].(string)}
		g.send(ack, "ack")
		g.restart()
		g.reject(ack)
	}
	g.reject(peek)
}

func TestGroupHintTransfer(t *testing.T) {
	for _, outcome := range []string{"ack", "sent", "unsure", "failed"} {
		t.Run(outcome, func(t *testing.T) {
			f, orig := groupHintStart(t, "张三")
			tree := turnsSnapshot(f)
			_, item, h := indexedGroupHint(t, tree)
			g := failureLoad(t, tree)
			g = hostCycle(t, g, false)
			g = failureLoad(t, turnsSnapshot(g))
			_, next, binding := indexedGroupHint(t, turnsSnapshot(g))
			if item != next || h != binding {
				t.Fatal("ordinary export changed model or route")
			}
			peek := zoneInput{Op: "dispatch-peek"}
			n := g.send(peek, "notice")
			if n["kind"] != "model-hint" || n["request"] != "" || n["to"] != item.To || n["parts"].([]string)[0] != item.Text || len(g.z.turns) != 0 {
				t.Fatal("rehydrated a turn or changed the hint")
			}
			if n["id"] == orig["id"] {
				t.Fatal("runtime receipt reused after import")
			}
			g.reject(zoneInput{Op: "ack", ID: orig["id"].(string)})
			ack := zoneInput{Op: "ack", ID: n["id"].(string)}
			bad := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "项目组(3)"})
			saved := zoneInput{Op: "unsent", ID: bad.ID}
			switch outcome {
			case "ack":
				g.send(ack, "ack")
			case "sent":
				expectDrain(g, deliveryObservation(n, 0, deliveryTextSeen("主控", item.Text)), "sent", true, 1500)
			case "unsure":
				expectDrain(g, deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true}, {}}}), "unsure", true, 1500)
			case "failed":
				expectDrain(g, bad, "retry", false, 0)
				g.restart()
				expectDrain(g, bad, "failed", true, 0)
				g = hostCycle(t, g, true)
				if got := g.send(saved, "unsent"); got["text"] != item.Text || got["to"] != "主控" {
					t.Fatal("wrong restored archive")
				}
				issue := deliveryIssue(g, "切不到这个对话")
				g.send(zoneInput{Op: "ack", ID: issue["id"].(string)}, "ack")
			}
			g.restart()
			g.reject(bad)
			g.reject(ack)
			g.reject(peek)
			if outcome != "failed" {
				g.reject(saved)
			}
		})
	}
}

func TestGroupHintRevocation(t *testing.T) {
	f, _ := groupHintStart(t, "张三")
	tree := turnsSnapshot(f)
	old := groupHintRoster("picked", "high", "主控", "张三", "李四")
	for _, change := range []struct {
		name   string
		roster zoneInput
	}{
		{"member", groupHintRoster("picked", "high", "主控", "李四")},
		{"primary", groupHintRoster("picked", "high", "乙方", "张三", "李四")},
		{"model", groupHintRoster("another", "high", "主控", "张三", "李四")},
		{"effort", groupHintRoster("picked", "low", "主控", "张三", "李四")},
		{"self", zoneInput{Op: "roster", Roster: bytes.ReplaceAll(old.Roster, []byte("助手"), []byte("另一助手"))}},
		{"group", zoneInput{Op: "roster", Roster: bytes.ReplaceAll(old.Roster, []byte("项目组"), []byte("其他群"))}},
		{"agent", zoneInput{Op: "roster", Roster: bytes.ReplaceAll(old.Roster, []byte("codex"), []byte("claude"))}},
	} {
		for _, phase := range []string{"presented", "retry", "archive"} {
			t.Run(change.name+"/"+phase, func(t *testing.T) {
				g := failureLoad(t, tree)
				peek := zoneInput{Op: "dispatch-peek"}
				n := g.send(peek, "notice")
				bad := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "其他会话"})
				saved := zoneInput{Op: "unsent", ID: bad.ID}
				if phase != "presented" {
					expectDrain(g, bad, "retry", false, 0)
				}
				if phase == "archive" {
					expectDrain(g, bad, "failed", true, 0)
					g.send(saved, "unsent")
					n = deliveryIssue(g, "unsent/")
				}
				g.send(change.roster, "roster")
				g.restart()
				g.reject(bad)
				g.reject(peek)
				g.reject(zoneInput{Op: "ack", ID: n["id"].(string)})
				g.reject(saved)
				g.send(old, "roster")
				g.restart()
				g.reject(peek)
				g.reject(saved)
				if g.z.unsentCount() != 0 || len(g.z.dispatch.notes) != 0 || len(listArchive(g, "unsent")) != 0 {
					t.Fatal("revoked hint returned")
				}
			})
		}
	}
}

func TestGroupHintPendingChange(t *testing.T) {
	for _, change := range []zoneInput{
		groupHintRoster("picked", "high", "乙方", "张三", "李四"),
		groupHintRoster("other", "high", "主控", "张三", "李四"),
	} {
		f := collectionStart(t, false)
		f.send(groupHintRoster("picked", "high", "主控", "张三", "李四"), "roster")
		id := f.send(groupHintMessage("张三"), "forward")["id"].(string)
		f.send(change, "roster")
		if _, err := f.z.nativeSnapshot(); err == nil {
			t.Fatal("ordinary import would bind this turn to a new administrator or model")
		}
		f = hostCycle(t, f, true)
		f.send(zoneInput{Op: "act", ID: id, Answer: "Unknown model"}, "completed")
		peek := zoneInput{Op: "dispatch-peek"}
		group := f.send(peek, "outbox")
		if group["to"] != "项目组" || group["parts"].([]string)[0] != "张三：Unknown model" {
			t.Fatal("lost original group response")
		}
		f.send(zoneInput{Op: "ack", ID: group["id"].(string)}, "ack")
		f.restart()
		f.reject(peek)
	}
}

func TestGroupHintRejectDetached(t *testing.T) {
	f, _ := groupHintStart(t, "张三")
	tree := turnsSnapshot(f)
	other, _ := groupHintStart(t, "李四")
	_, second, swap := indexedGroupHint(t, turnsSnapshot(other))
	for _, mode := range []string{"no-index", "no-binding", "unused", "speaker", "group", "slot", "admin", "admin-slot", "self", "work", "comm", "model", "effort", "engine", "body", "target", "kind", "times", "to", "old-revision", "private-index", "waiting-index", "swap", "roster-model"} {
		t.Run(mode, func(t *testing.T) {
			cp := maps.Clone(tree)
			m, item, h := indexedGroupHint(t, cp)
			id := item.ID
			rev := uint8(zoneRevision)
			delete(cp, "snapshot.json")
			switch mode {
			case "unused":
				m.GroupHints["other"] = h
			case "speaker":
				h.Member = "李四"
			case "group":
				h.Peer = "其他群"
			case "slot":
				h.Slot = "g2"
			case "admin":
				h.To = "乙方"
			case "admin-slot":
				h.ToSlot = "2"
			case "self":
				h.Self = "另一助手"
			case "work":
				h.Work = "ws03"
			case "comm":
				h.Comm = "ws04"
			case "model":
				h.Choice.Model = "another"
			case "effort":
				h.Choice.Effort = "low"
			case "engine":
				h.Choice.Agent = "claude"
			case "body":
				item.Text += "！"
			case "target":
				item.Target = h.Agent
			case "kind":
				item.Kind = "notice"
			case "times":
				item.Times = &nativeTimes{}
			case "to":
				item.To = "项目组"
			case "old-revision":
				rev = 42
			case "private-index":
				m.ModelHints = map[string]nativeModelHint{id: {}}
			case "waiting-index":
				m.GroupWaiting = map[string]nativeGroupWaiting{id: {}}
			case "swap":
				if item.Text != second.Text || item.ID[:6] == second.ID[:6] {
					t.Fatal("fixture did not distinguish two speakers with identical notices")
				}
				h = swap
			case "roster-model":
				cp[nativeControl] = bytes.ReplaceAll(cp[nativeControl], []byte("picked"), []byte("other"))
				if bytes.Equal(cp[nativeControl], tree[nativeControl]) {
					t.Fatal("roster fixture unchanged")
				}
			}
			cp[groupWaitKey] = nativeJSON([]nativeReply{item})
			h.Binding = h.checksum(item)
			m.GroupHints[id] = h
			if mode == "no-binding" {
				m.GroupHints = nil
			}
			if mode != "no-index" {
				m.seal(cp)
			}
			hist := &zoneHistory{Version: 1, Epoch: f.z.now, QueueClock: true, SeedRevision: rev, Bridge: &bridgeSeed{Files: cp}}
			if _, err := replayConnectionHistory(t, hist); err == nil {
				t.Fatal("accepted a detached group notice")
			}
		})
	}
}

func TestGroupHintHostAndLegacyIndex(t *testing.T) {
	f, _ := groupHintStart(t, "张三")
	files, err := f.z.hostFiles(false)
	if err != nil {
		t.Fatal(err)
	}
	host, err := checkHostFiles(files)
	key := hostRouteIndex(f.z.comm)
	var m nativeIndex
	if err != nil || json.Unmarshal(files[key], &m) != nil || len(m.GroupHints) != 1 {
		t.Fatal("missing host binding")
	}
	m.GroupHints = nil
	files[key] = nativeJSON(m)
	host.Hashes[key] = digestFile(files[key])
	files[wxbridge.HostIndexFile] = nativeJSON(host)
	if !host.matches(files) {
		t.Fatal("invalid outer digest")
	}
	if z, err := readHostSnapshot(t.Context(), files); err == nil {
		z.close()
		t.Fatal("stripped host binding accepted")
	}
	_, item, _ := indexedGroupHint(t, turnsSnapshot(f))
	for _, id := range []string{"abcdeffed123", item.ID} {
		item.ID = id
		tree := wxbridge.BridgeTree{nativeControl: []byte(f.z.roster), groupWaitKey: nativeJSON([]nativeReply{item})}
		h := &zoneHistory{Version: 1, Epoch: time.Unix(1700000000, 0).UTC(), QueueClock: true, SeedRevision: 42, Bridge: &bridgeSeed{Files: tree}}
		g, err := replayConnectionHistory(t, h)
		if err != nil {
			t.Fatal("rejected an old unindexed ID", err)
		}
		if raw := g.send(zoneInput{Op: "dispatch-peek"}, "notice"); raw["kind"] != "notice" || raw["to"] != "主控" || g.z.dispatch.notes[0].member != "" {
			t.Fatal("inferred speaker from plain text")
		}
		if groupHintID(id) {
			if _, err := g.z.nativeSnapshot(); err == nil {
				t.Fatal("exported an ambiguous reserved ID")
			}
		}
	}
}

func TestGroupHintPreservesWaitingBytes(t *testing.T) {
	// This is the v39-v42 wire order, including the optional request.
	// Both the old ID scope and row checksum depend on the exact bytes.
	const wire = `{"comm":"ws02","work":"ws01","to":"主控","to_slot":"1","peer":"项目组","slot":"g1","self":"助手","member":"张三","agent":"codex","minutes":3,"request":"req-1","binding":"fixed"}`
	var w nativeGroupWaiting
	if err := json.Unmarshal([]byte(wire), &w); err != nil || !bytes.Equal(nativeJSON(w), []byte(wire)) {
		t.Fatal("changed the pre-v43 group waiting index", err)
	}
	scope := strings.Replace(wire, `"request":"req-1","binding":"fixed"`, `"binding":""`, 1)
	if w.idBinding() != groupWaitingMarker+digestFile([]byte(scope))[:24] {
		t.Fatal("changed pre-v43 waiting ID scope")
	}
}
