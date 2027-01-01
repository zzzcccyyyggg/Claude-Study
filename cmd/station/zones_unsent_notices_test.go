package main

import (
	"bytes"
	"maps"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

func missingNoticeStart(t *testing.T) (*collectionFlow, row) {
	t.Helper()
	f := collectionStart(t, false)
	id := f.send(collectionMsg("missing-output"), "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Answer: "已整理 data/transfer/out/日报.txt"}, "completed")
	peek := zoneInput{Op: "dispatch-peek"}
	body := f.send(peek, "outbox")
	f.send(zoneInput{Op: "ack", ID: body["id"].(string)}, "ack")
	n := f.send(peek, "notice")
	if n["kind"] != "output" || n["to"] != "主控" || n["attachment"] != nil || n["file"].(wxbridge.FileDecision).Reason != "not-found" {
		t.Fatal(n)
	}
	return f, n
}

const missingQueue = nativeRoot + "sendq.json"

func TestUnsentMissingNotice(t *testing.T) {
	f, n := missingNoticeStart(t)
	tree := turnsSnapshot(f)
	wire, err := nativeList[nativeReply](tree[missingQueue], 256)
	if err != nil || len(wire) != 1 || !missingOutputID(wire[0].ID) || wire[0].To != "主控" ||
		wire[0].Kind != "" || wire[0].Target != "" || wire[0].Text != n["parts"].([]string)[0] ||
		bytes.Contains(tree[missingQueue], []byte("\"kind\"")) {
		t.Fatal("incorrect wire fields", err)
	}
	wrong := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "其他会话"})
	saved := zoneInput{Op: "unsent", ID: wrong.ID}
	f.reject(zoneInput{Op: "drain", ID: wrong.ID, Mode: "missing"})
	expectDrain(f, wrong, "retry", false, 0)
	f.reject(saved)
	f.reject(zoneInput{Op: "ack", ID: wrong.ID})
	f.restart()
	expectDrain(f, wrong, "failed", true, 0)
	f.reject(wrong)
	f = hostCycle(t, f, true)
	got := f.send(saved, "unsent")
	if got["text"] != wire[0].Text || got["to"] != "主控" || len(f.z.dispatch.notes) != 1 {
		t.Fatal("wrong archive or warning")
	}
	issue := deliveryIssue(f, "切不到这个对话")
	if strings.Contains(issue["parts"].([]string)[0], "日报.txt") {
		t.Fatal("failed text leaked into warning")
	}
	observeAnswerFailure(f, n, got, issue, &wire[0])
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.restart()
	f.reject(saved)
	f.reject(zoneInput{Op: "dispatch-peek"})
	if len(listArchive(f, "unsent")) != 0 {
		t.Fatal("visible after file grant removal")
	}
	f.send(zoneInput{Op: "file-link"}, "file-link")
	f.restart()
	f.send(saved, "unsent")
	issue = deliveryIssue(f, "unsent/")
	warning := deliveryObservation(issue, 0, wxbridge.ChatEvidence{Title: "其他会话"})
	expectDrain(f, warning, "retry", false, 0)
	f.restart()
	expectDrain(f, warning, "failed", true, 0)
	f.reject(warning)
	f.reject(zoneInput{Op: "dispatch-peek"})
	if len(listArchive(f, "unsent")) != 1 {
		t.Fatal("warning recursively archived")
	}
	f.send(controlRoster("替代"), "roster")
	f.restart()
	f.reject(saved)
	if len(listArchive(f, "unsent")) != 0 {
		t.Fatal("archive transferred to replacement")
	}
}

func TestUnsentMissingNoticeTransfer(t *testing.T) {
	f, first := missingNoticeStart(t)
	tree := turnsSnapshot(f)
	f = failureLoad(t, tree)
	f = hostCycle(t, f, false)
	f = failureLoad(t, turnsSnapshot(f))
	if !bytes.Equal(tree[missingQueue], turnsSnapshot(f)[missingQueue]) {
		t.Fatal("plain wire changed on second transfer")
	}
	f.reject(zoneInput{Op: "ack", ID: first["id"].(string)})
	peek := zoneInput{Op: "dispatch-peek"}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(peek)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	n := f.send(peek, "notice")
	if n["kind"] != "output" || n["to"] != "主控" || n["attachment"] != nil || n["file"] == nil ||
		n["file"].(wxbridge.FileDecision).Reason != "not-found" || n["parts"].([]string)[0] != first["parts"].([]string)[0] {
		t.Fatal("lost the missing-file decision or recipient")
	}
	fail := zoneInput{Op: "drain", ID: n["id"].(string), Mode: "error"}
	expectDrain(f, fail, "retry", false, 0)
	f = hostCycle(t, f, true)
	expectDrain(f, fail, "failed", true, 0)
	f.restart()
	f.reject(fail)
	if got := f.send(zoneInput{Op: "unsent", ID: fail.ID}, "unsent"); got["to"] != "主控" || got["text"] != first["parts"].([]string)[0] {
		t.Fatal("wrong migrated archive")
	}
	issue := deliveryIssue(f, "微信桥出了意外")
	f.send(zoneInput{Op: "ack", ID: issue["id"].(string)}, "ack")
	f.restart()
	f.reject(peek)
	if len(listArchive(f, "unsent")) != 1 {
		t.Fatal("lost or duplicated archived text")
	}
}

func TestUnsentMissingNoticeSecondContact(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	q := collectionMsg("second-contact")
	q.Message.Title = "乙方"
	id := f.send(q, "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Answer: "已整理 data/transfer/out/日报.txt"}, "completed")
	peek := zoneInput{Op: "dispatch-peek"}
	body := f.send(peek, "outbox")
	f.send(zoneInput{Op: "ack", ID: body["id"].(string)}, "ack")
	f = hostCycle(t, failureLoad(t, turnsSnapshot(f)), false)
	n := f.send(peek, "notice")
	if n["to"] != "乙方" || n["kind"] != "output" {
		t.Fatal("missing-file note moved away from the requesting contact")
	}
	wrong := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "主控"})
	expectDrain(f, wrong, "retry", false, 0)
	f.restart()
	expectDrain(f, wrong, "failed", true, 0)
	saved := zoneInput{Op: "unsent", ID: wrong.ID}
	issue := f.send(peek, "notice")
	if got := f.send(saved, "unsent"); got["to"] != "乙方" || got["text"] != n["parts"].([]string)[0] ||
		issue["kind"] != "delivery-issue" || issue["to"] != "乙方" {
		t.Fatal("archive or warning was redirected to the primary contact")
	}
	f.send(turnsRoster("主控", "替代"), "roster")
	f.restart()
	f.reject(saved)
	f.reject(peek)
	f.reject(zoneInput{Op: "ack", ID: issue["id"].(string)})
}

func TestUnsentMissingNoticeRejectDetached(t *testing.T) {
	f, _ := missingNoticeStart(t)
	tree := turnsSnapshot(f)
	items, err := nativeList[nativeReply](tree[missingQueue], 256)
	if err != nil || len(items) != 1 {
		t.Fatal(err)
	}
	item := items[0]
	for _, mode := range []string{"no-index", "no-binding", "filename", "slot", "grant", "receiver", "text"} {
		t.Run(mode, func(t *testing.T) {
			cp := maps.Clone(tree)
			m, err := readNativeIndex(cp)
			if err != nil {
				t.Fatal(err)
			}
			c := m.Replies[item.ID]
			if c.Missing != "日报.txt" || !c.Route.Files {
				t.Fatal("missing file binding")
			}
			delete(cp, "snapshot.json")
			edited := item
			switch mode {
			case "filename":
				c.Missing = "另一个.txt"
				edited.Text = missingOutputText(c.Missing)
			case "slot":
				c.Slot = "wrong"
			case "grant":
				c.Route.Files = false
			case "receiver":
				edited.To = "乙方"
			case "text":
				edited.Text += "！"
			}
			c.SHA256 = c.digest(edited)
			m.Replies[item.ID] = c
			if mode == "no-binding" {
				delete(m.Replies, item.ID)
			}
			cp[missingQueue] = nativeJSON([]nativeReply{edited})
			if mode != "no-index" {
				m.seal(cp)
			}
			h := &zoneHistory{Version: 1, QueueClock: true, Epoch: time.Unix(1700000000, 0).UTC(), SeedRevision: zoneRevision, Bridge: &bridgeSeed{Files: cp}}
			if _, err := replayConnectionHistory(t, h); err == nil {
				t.Fatal("accepted a detached missing-file warning")
			}
		})
	}
}

func TestUnsentMissingNoticeNoArchive(t *testing.T) {
	for _, mode := range []string{"sent", "unsure", "ack", "explicit-output", "explicit-notice", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			f, n := missingNoticeStart(t)
			id := n["id"].(string)
			if strings.HasPrefix(mode, "explicit-") {
				// A legacy output or explicit notice has no missing-file decision.
				// The body alone cannot turn it into a private missing-file message.
				tree := nativeFailureSeed()
				tree[missingQueue] = nativeJSON([]nativeReply{{ID: "abcdef123456", Kind: strings.TrimPrefix(mode, "explicit-"), To: "主控", Text: n["parts"].([]string)[0]}})
				f = failureLoad(t, tree)
				n = f.send(zoneInput{Op: "dispatch-peek"}, "notice")
				id = n["id"].(string)
			}
			bad := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "其他会话"})
			switch mode {
			case "ack":
				f.send(zoneInput{Op: "ack", ID: id}, "ack")
			case "revoked":
				f.send(controlRoster("替代"), "roster")
			case "sent":
				expectDrain(f, deliveryObservation(n, 0, deliveryTextSeen("主控", n["parts"].([]string)[0])), "sent", true, 1500)
			case "unsure":
				expectDrain(f, deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true}, {}}}), "unsure", true, 1500)
			default:
				expectDrain(f, bad, "retry", false, 0)
				expectDrain(f, bad, "failed", true, 0)
			}
			f.restart()
			f.reject(bad)
			f.reject(zoneInput{Op: "ack", ID: id})
			f.reject(zoneInput{Op: "unsent", ID: id})
			f.reject(zoneInput{Op: "dispatch-peek"})
			if len(listArchive(f, "unsent")) != 0 {
				t.Fatal("unexpected archive")
			}
		})
	}
}
