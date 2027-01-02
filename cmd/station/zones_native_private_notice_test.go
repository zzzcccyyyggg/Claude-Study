package main

import (
	"bytes"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

func privateNoticeFlow(t *testing.T, reason string) *collectionFlow {
	t.Helper()
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	answerTurn(f, "乙方", "file-owner")
	f.send(directoryPut("报告.txt", "乙方合成文件"), "workspace-output")
	scanOutputs(f, 2)
	item := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if item["kind"] != "output" || item["to"] != "乙方" || item["attachment"] == nil {
		t.Fatal(item)
	}
	q := zoneInput{Op: "drain", ID: item["id"].(string), Mode: reason}
	status, delay := "failed", int64(1500)
	switch reason {
	case "unsure":
		q = deliveryObservation(item, 0, wxbridge.ChatEvidence{Title: "乙方", Checks: []wxbridge.ChatCheck{{Cleared: true}}})
		status = "unsure"
	case "switch":
		q = deliveryObservation(item, 0, wxbridge.ChatEvidence{Title: "主控"})
		delay = 0
		expectDrain(f, q, "retry", false, delay)
	case "error", "not-pasted", "not-sent":
		if reason == "not-pasted" {
			q = deliveryObservation(item, 0, wxbridge.ChatEvidence{Title: "乙方", NotPasted: true})
		} else if reason == "not-sent" {
			q = deliveryObservation(item, 0, wxbridge.ChatEvidence{Title: "乙方", Checks: []wxbridge.ChatCheck{{}, {}}})
		}
		expectDrain(f, q, "retry", false, delay)
		f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
	case "missing":
	default:
		t.Fatal(reason)
	}
	expectDrain(f, q, status, true, delay)
	f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
	f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "mode")
	low := int64(499)
	tick := f.tick(bridgeTickInput{FreeMB: &low})
	if tick["state"] != "paused" || tick["housekeeping"].(row)["notices"] != 2 {
		t.Fatal(tick)
	}
	f.reject(zoneInput{Op: "dispatch-peek"})
	f.restart()
	f.reject(zoneInput{Op: "dispatch-peek"})
	return f
}

func inspectPrivateNotices(t *testing.T, tree wxbridge.BridgeTree, reason string) []nativeReply {
	t.Helper()
	items, err := nativeList[nativeReply](tree[missingQueue], 3)
	if err != nil || len(items) != 3 {
		t.Fatal("expected one file alert and two disk warnings", err, items)
	}
	m, err := readNativeIndex(tree)
	if err != nil || len(m.Replies) != 3 || len(m.Stages) != 0 {
		t.Fatal("missing index or stale attachment", err)
	}
	for i, item := range items {
		c := m.Replies[item.ID]
		if item.Kind != "notice" || !privateNoticeID(item.ID) || item.Path != "" || item.Media != "" ||
			item.Times != nil || item.Target != "" || c.Notice == nil || c.Route.Files != (i == 0) ||
			c.To != item.To || item.To != []string{"乙方", "主控", "乙方"}[i] || c.Slot != []string{"2", "1", "2"}[i] {
			t.Fatal(i, item, c)
		}
		if i == 0 {
			n := wxbridge.DrainResult{Kind: "file", Reason: reason, Notice: true}
			if c.Notice.Reason != reason || item.Text != n.NoticeText("报告.txt") {
				t.Fatal(c, item)
			}
		} else if c.Notice.Reason != "disk-low" || item.Text != wxbridge.DiskNoticeText(499) {
			t.Fatal(c, item)
		}
	}
	return items
}

func TestNativePrivateNoticeReplay(t *testing.T) {
	for _, reason := range []string{"unsure", "missing", "switch", "error", "not-pasted", "not-sent"} {
		t.Run(reason, func(t *testing.T) {
			f := privateNoticeFlow(t, reason)
			// The original full-history representation remains replayable.
			backup := hostCycle(t, f, true)
			backup.restart()
			backup.reject(zoneInput{Op: "dispatch-peek"})
			tree := turnsSnapshot(f)
			items := inspectPrivateNotices(t, tree, reason)
			if !bytes.Equal(turnsSnapshot(backup)[missingQueue], tree[missingQueue]) {
				t.Fatal("backup changed private notice rows")
			}
			g := nativeStoreFlow(t, nativeFresh(t, tree))
			g.restart()
			g = hostCycle(t, g, false)
			g.restart()
			g = hostCycle(t, g, true)
			g.restart()
			if !bytes.Equal(turnsSnapshot(g)[missingQueue], tree[missingQueue]) {
				t.Fatal("ordinary migration changed private notice rows")
			}
			g.reject(zoneInput{Op: "dispatch-peek"})
			g.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 2}, "mode")
			peek := zoneInput{Op: "dispatch-peek"}
			issue := g.send(peek, "notice")
			if issue["kind"] != "delivery-issue" || issue["to"] != "乙方" || issue["attachment"] != nil ||
				!slices.Equal(issue["parts"].([]string), []string{items[0].Text}) {
				t.Fatal(issue)
			}
			g.send(zoneInput{Op: "file-unlink"}, "file-unlink")
			g.reject(zoneInput{Op: "ack", ID: issue["id"].(string)})
			if _, err := g.z.nativeSnapshot(); err == nil {
				t.Fatal("exported suspended file notice without a grant")
			}
			disk := g.send(peek, "notice")
			if disk["kind"] != "disk-low" || disk["to"] != "主控" {
				t.Fatal("suspended attachment blocked unrelated warning", disk)
			}
			g.send(zoneInput{Op: "ack", ID: disk["id"].(string)}, "ack")
			g.send(zoneInput{Op: "file-link"}, "file-link")
			g.restart()
			if g.send(peek, "notice")["id"] != issue["id"] {
				t.Fatal("file notice changed after reauthorization")
			}
			for _, kind := range []string{"delivery-issue", "disk-low"} {
				n := g.send(peek, "notice")
				if n["kind"] != kind || n["to"] != "乙方" || n["attachment"] != nil {
					t.Fatal(n)
				}
				wrong := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "项目组(3)"})
				expectDrain(g, wrong, "retry", false, 0)
				if _, err := g.z.nativeSnapshot(); err == nil {
					t.Fatal("lost in-progress attempt in ordinary export")
				}
				g.restart()
				expectDrain(g, wrong, "failed", true, 0)
				g.reject(wrong)
				g.reject(zoneInput{Op: "unsent", ID: wrong.ID})
			}
			g.restart()
			g.reject(peek)
			if len(listArchive(g, "unsent")) != 0 || g.send(zoneInput{Op: "delivery-status"}, "delivery-status")["unsent"] != 0 {
				t.Fatal("a failed notice spawned a new archive")
			}
		})
	}
}

func TestNativePrivateNoticeStageExpiry(t *testing.T) {
	tree := turnsSnapshot(startNativeStage(t))
	idx, err := readNativeIndex(tree)
	if err != nil || len(idx.Stages) != 1 {
		t.Fatal("expected a staged attachment", err)
	}
	for id, stage := range idx.Stages {
		stage.At = idx.At.Add(-24*time.Hour - time.Second)
		idx.Stages[id] = stage
	}
	tree["snapshot.json"] = nativeJSON(idx)
	f := nativeStoreFlow(t, nativeFresh(t, tree))
	f = hostCycle(t, f, false)
	f.restart()
	peek := zoneInput{Op: "dispatch-peek"}
	n := f.send(peek, "notice")
	result := wxbridge.DrainResult{Kind: "file", Reason: "missing", Notice: true}
	if n["to"] != "主控" || n["kind"] != "delivery-issue" || n["attachment"] != nil ||
		!slices.Equal(n["parts"].([]string), []string{result.NoticeText("报告.txt")}) {
		t.Fatal(n)
	}
	f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	f = hostCycle(t, f, false)
	f.restart()
	f.reject(peek)
}

func TestNativePrivateNoticeWithdraw(t *testing.T) {
	f := privateNoticeFlow(t, "missing")
	f = hostCycle(t, f, false)
	f.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 2}, "mode")
	peek := zoneInput{Op: "dispatch-peek"}
	old := f.send(peek, "notice")
	f.send(turnsRoster("主控", "替代"), "roster")
	f.send(turnsRoster("主控", "乙方"), "roster")
	f.reject(zoneInput{Op: "ack", ID: old["id"].(string)})
	f.restart()
	f = nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))
	f.restart()
	left := f.send(peek, "notice")
	if left["kind"] != "disk-low" || left["to"] != "主控" {
		t.Fatal(left)
	}
	f.send(zoneInput{Op: "ack", ID: left["id"].(string)}, "ack")
	f = hostCycle(t, f, false)
	f.restart()
	f.reject(peek)
	f.reject(zoneInput{Op: "ack", ID: old["id"].(string)})
}

func TestNativePrivateNoticeBindings(t *testing.T) {
	tree := turnsSnapshot(privateNoticeFlow(t, "unsure"))
	base := inspectPrivateNotices(t, tree, "unsure")
	for _, mode := range []string{"index", "binding", "slot", "grant", "file", "text", "kind", "target", "disk", "recipient", "group"} {
		t.Run(mode, func(t *testing.T) {
			cp := maps.Clone(tree)
			idx, err := readNativeIndex(cp)
			if err != nil {
				t.Fatal(err)
			}
			delete(cp, "snapshot.json")
			rows := slices.Clone(base)
			row := &rows[0]
			if mode == "disk" || mode == "group" {
				row = &rows[1]
			}
			c := idx.Replies[row.ID]
			switch mode {
			case "slot":
				c.Slot = "1"
			case "grant":
				c.Route.Files = false
			case "file":
				c.Notice.Name = "新报告.txt"
				row.Text = strings.ReplaceAll(row.Text, "报告.txt", c.Notice.Name)
			case "text":
				row.Text += "!"
			case "kind":
				row.Kind = ""
			case "target":
				row.Target = "codex"
			case "disk":
				c.Notice.FreeMB = 500
			case "recipient":
				row.To, c.To, c.Slot = "主控", "主控", "1"
			case "group":
				row.To, c.To, c.Slot = "项目组", "项目组", "g1"
			}
			c.SHA256 = c.digest(*row)
			idx.Replies[row.ID] = c
			if mode == "binding" {
				delete(idx.Replies, row.ID)
			}
			cp[missingQueue] = nativeJSON(rows)
			if mode != "index" {
				idx.seal(cp)
			}
			h := &zoneHistory{Version: 1, QueueClock: true, Epoch: idx.At, SeedRevision: zoneRevision, Bridge: &bridgeSeed{Files: cp}}
			if _, err := replayConnectionHistory(t, h); err == nil {
				t.Fatal("accepted an incomplete or mismatched private attachment notice")
			}
		})
	}
}

func TestNativePrivateNoticeScope(t *testing.T) {
	// A legacy explicit notice can have identical wording but no offline
	// provenance. Keep its generic kind and do not invent a new file grant.
	text := wxbridge.DiskNoticeText(12)
	tree := nativeFailureSeed()
	tree[missingQueue] = nativeJSON([]nativeReply{{ID: "old-notice", Kind: "notice", To: "主控", Text: text}})
	f := failureLoad(t, tree)
	f.restart()
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["kind"] != "notice" || !slices.Equal(n["parts"].([]string), []string{text}) {
		t.Fatal(n)
	}
	f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	g := collectionStart(t, false)
	answer := g.send(collectionMsg("failed"), "forward")
	g.send(zoneInput{Op: "act", ID: answer["id"].(string), Answer: "合成正文"}, "completed")
	body := g.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	bad := zoneInput{Op: "drain", ID: body["id"].(string), Mode: "error"}
	expectDrain(g, bad, "retry", false, 0)
	expectDrain(g, bad, "failed", true, 0)
	if _, err := g.z.nativeSnapshot(); err == nil {
		t.Fatal("exported a text alert referencing an unavailable unsent archive")
	}
	g = hostCycle(t, g, true)
	deliveryIssue(g, "unsent/")
	g.send(zoneInput{Op: "unsent", ID: bad.ID}, "unsent")
}

func TestNativePrivateNoticeLegacyBackup(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控"), "roster")
	f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "mode")
	low := int64(0)
	tick := f.tick(bridgeTickInput{FreeMB: &low})
	if tick["state"] != "paused" || len(f.z.dispatch.notes) != 1 {
		t.Fatal(tick)
	}
	// A pre-upgrade full backup could contain kind=disk-low. Preserve
	// that projection byte-for-byte for transcript validation.
	project := func() wxbridge.BridgeTree {
		t.Helper()
		tree, err := f.z.routeSnapshot(true, true, true)
		if err != nil {
			t.Fatal(err)
		}
		return tree
	}
	current := project()
	rows, err := nativeList[nativeReply](current[missingQueue], 1)
	if err != nil || len(rows) != 1 || rows[0].Kind != "disk-low" || privateNoticeID(rows[0].ID) {
		t.Fatal(rows, err)
	}
	f.z.dispatch.notes[0].privateNotice = nil
	if !maps.EqualFunc(current, project(), bytes.Equal) {
		t.Fatal("legacy backup projection changed")
	}
	if _, err := f.z.nativeSnapshot(); err == nil {
		t.Fatal("an unverified textual match was promoted")
	}
	g := hostCycle(t, f, true)
	g.restart()
	rows, err = nativeList[nativeReply](turnsSnapshot(g)[missingQueue], 1)
	if err != nil || len(rows) != 1 || rows[0].Kind != "notice" || rows[0].Text != wxbridge.DiskNoticeText(0) ||
		!privateNoticeID(rows[0].ID) {
		t.Fatal(rows, err)
	}
}
