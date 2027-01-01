package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

func nativeFailureSeed() wxbridge.BridgeTree {
	return wxbridge.BridgeTree{
		nativeControl:             []byte(`{"contacts":[{"name":"主控"}]}`),
		nativeRoot + "sendq.json": []byte(`[{"id":"abcdef123456","target":"codex","to":"主控","text":"[codex] 核对完毕"},{"id":"abcdef234567","kind":"notice","to":"主控","text":"稍后查看"}]`),
	}
}

func failureLoad(t *testing.T, tree wxbridge.BridgeTree) *collectionFlow {
	t.Helper()
	h := &zoneHistory{Version: 1, QueueClock: true, Epoch: time.Unix(1700000000, 0).UTC(),
		SeedRevision: zoneRevision, Bridge: &bridgeSeed{Files: tree}}
	g, err := replayConnectionHistory(t, h)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestNativeFailurePlainText(t *testing.T) {
	for _, group := range []bool{false, true} {
		for _, kind := range []string{"", "answer"} {
			t.Run(fmt.Sprintf("group=%t/kind=%s", group, kind), func(t *testing.T) {
				tree := reviewTree(group, 1)
				const key = nativeRoot + "sendq.json"
				items, err := nativeList[nativeReply](tree[key], 256)
				if err != nil || len(items) != 1 {
					t.Fatal(err)
				}
				items[0].Kind = kind
				tree[key] = nativeJSON(items)
				g := failureLoad(t, tree)
				for _, backup := range []bool{false, true} {
					g = hostCycle(t, g, backup)
				}
				out := turnsSnapshot(g)
				if !bytes.Equal(out[key], tree[key]) {
					t.Fatalf("changed kind or text: %s", out[key])
				}
				g = failureLoad(t, out)
				peek := zoneInput{Op: "dispatch-peek"}
				row := g.send(peek, "notice")
				bad := deliveryObservation(row, 0, wxbridge.ChatEvidence{Title: "其他会话"})
				saved := zoneInput{Op: "unsent", ID: bad.ID}
				expectDrain(g, bad, "retry", false, 0)
				g.reject(saved)
				g.restart()
				expectDrain(g, bad, "failed", true, 0)
				g.reject(bad)
				g = hostCycle(t, g, true)
				got := g.send(saved, "unsent")
				if got["to"] != items[0].To || got["text"] != items[0].Text {
					t.Fatal("wrong archive owner or text", got)
				}
				checkReview(g, 0)
				issue := deliveryIssue(g, "切不到这个对话")
				text := issue["parts"].([]string)[0]
				if strings.Contains(text, "已核对") || !strings.Contains(text, "unsent/") || strings.HasPrefix(text, "[群「合成组」] ") != group {
					t.Fatal("wrong failure notice", text)
				}
				wrong := deliveryObservation(issue, 0, wxbridge.ChatEvidence{Title: "其他会话"})
				expectDrain(g, wrong, "retry", false, 0)
				g.restart()
				expectDrain(g, wrong, "failed", true, 0)
				g.reject(peek)
				g.reject(zoneInput{Op: "unsent", ID: wrong.ID})
				if g.z.unsentCount() != 1 {
					t.Fatal("recursive notice archive")
				}
				g.send(turnsRoster("乙方"), "roster")
				g.restart()
				g.reject(saved)
				if g.z.unsentCount() != 0 {
					t.Fatal("revoked archive retained")
				}
			})
		}
	}
}

func TestNativeFailureExemptRows(t *testing.T) {
	for _, kind := range []string{"ack", "notice", "", "answer"} {
		for _, unknown := range []bool{false, true} {
			if !unknown && kind != "ack" && kind != "notice" {
				continue
			}
			tree := nativeFailureSeed()
			const key = nativeRoot + "sendq.json"
			tree[key] = nativeJSON([]nativeReply{{ID: "abcdef123456", Target: "codex", Kind: kind, To: "主控", Text: "[codex] 核对完毕"}})
			g := failureLoad(t, tree)
			g = failureLoad(t, turnsSnapshot(g))
			peek := zoneInput{Op: "dispatch-peek"}
			n := g.send(peek, "notice")
			if unknown {
				noProof := wxbridge.ChatEvidence{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true}, {}}}
				expectDrain(g, deliveryObservation(n, 0, noProof), "unsure", true, 1500)
			} else {
				bad := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "其他会话"})
				expectDrain(g, bad, "retry", false, 0)
				expectDrain(g, bad, "failed", true, 0)
			}
			g.restart()
			g.reject(peek)
			g.reject(zoneInput{Op: "unsent", ID: n["id"].(string)})
			if g.z.unsentCount() != 0 {
				t.Fatal("unexpected archive", kind, unknown)
			}
		}
	}
}

func TestNativeFailureRemainingParts(t *testing.T) {
	g := failureLoad(t, reviewTree(true, 3))
	peek := zoneInput{Op: "dispatch-peek"}
	first := g.send(peek, "notice")
	if first["kind"] != "answer" {
		t.Fatal(first)
	}
	wrong := deliveryObservation(first, 0, wxbridge.ChatEvidence{Title: "其他会话"})
	expectDrain(g, wrong, "retry", false, 0)
	expectDrain(g, wrong, "failed", true, 0)
	g.restart()
	checkReview(g, 2)
	if got := g.send(zoneInput{Op: "unsent", ID: wrong.ID}, "unsent"); got["text"] != first["parts"].([]string)[0] {
		t.Fatal("wrong segment archived")
	}
	for i := 2; i <= 3; i++ {
		next := g.send(peek, "notice")
		if next["to"] != "合成组" || !strings.HasPrefix(next["parts"].([]string)[0], fmt.Sprintf("甲（%d/3）：", i)) {
			t.Fatal("missing or reordered segment")
		}
		g.send(zoneInput{Op: "ack", ID: next["id"].(string)}, "ack")
		g.restart()
	}
	issue := deliveryIssue(g, "[群「合成组」] ")
	g.send(zoneInput{Op: "ack", ID: issue["id"].(string)}, "ack")
	g.reject(peek)
	checkReview(g, 0)
}

func TestNativeFailureKeepsFileGrant(t *testing.T) {
	_, tree, parts := partialFixture(t, true, true)
	g := nativeStoreFlow(t, nativeFresh(t, tree))
	peek := zoneInput{Op: "dispatch-peek"}
	first := g.send(peek, "notice")
	rejected := deliveryObservation(first, 0, wxbridge.ChatEvidence{Title: "其他会话"})
	expectDrain(g, rejected, "retry", false, 0)
	expectDrain(g, rejected, "failed", true, 0)
	if _, err := g.z.nativeSnapshot(); err == nil {
		t.Fatal("detached an unconfirmed segment from its file")
	}
	g = hostCycle(t, g, true)
	saved := zoneInput{Op: "unsent", ID: rejected.ID}
	if got := g.send(saved, "unsent"); got["text"] != parts[0] || got["to"] != first["to"] {
		t.Fatal("wrong archived segment", got)
	}
	g.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	g.restart()
	g.reject(saved)
	g.reject(peek)
	if g.z.unsentCount() != 0 {
		t.Fatal("file-scoped archive was still visible")
	}
	g.send(zoneInput{Op: "file-link"}, "file-link")
	g.restart()
	g.send(saved, "unsent")
	next := g.send(peek, "notice")
	if next["kind"] != "output" || next["to"] != first["to"] || next["attachment"].(*labFile).Name != "首件.txt" {
		t.Fatal("failed text lost the remaining attachment")
	}
}

// Captured on v0.1.64 before the failed-text change. A normalized old
// projection has an explicit notice, but the history retains the raw row.
func TestNativeFailureV36Receipts(t *testing.T) {
	const first = "notice-bridge-0-1-8e2d409b436b0414abe449467c4bbe2b"
	const second = "notice-bridge-0-2-8e2d409b436b0414abe449467c4bbe2b"
	peek := zoneInput{Op: "dispatch-peek"}
	bad := deliveryObservation(row{"id": first}, 0, wxbridge.ChatEvidence{Title: "其他会话"})
	events := []zoneInput{peek, bad, bad, peek, {Op: "ack", ID: second}}
	hashes := []string{
		"1959fad7a270730137048854537a8fe92849b4891e9f1a0b054d7ec1843d1503",
		"7327f900b2322d105613d9e0fd3ee925b1da8f625bc2d8f11ef4e561c9e966fa",
		"fc0c2f3c3b1e8fb26aff4ba09d150f6a0ac0bdbdfe60a38d857880ccade5e25f",
		"50b72598ae796934f7960e50b6610bbc75aba2cdef6dd09c9892a5dce3dad2da",
		"7efe3ef25ebceedcaad00e4f084264542159530920269bf0a9a86cfd17ae37d3",
	}
	h := &zoneHistory{Version: 1, QueueClock: true, Epoch: time.Unix(1700000000, 0).UTC(), SeedRevision: 36, Bridge: &bridgeSeed{Files: nativeFailureSeed()}}
	for i, input := range events {
		digest, err := hex.DecodeString(hashes[i])
		if err != nil || len(digest) != 32 {
			t.Fatal("invalid old fixture")
		}
		h.Events = append(h.Events, zoneRecord{Dispatch: true, Revision: 36, Request: input, Result: [32]byte(digest)})
	}
	original := nativeJSON(h.Events)
	g, err := replayConnectionHistory(t, h)
	if err != nil {
		t.Fatal(err)
	}
	g = hostCycle(t, g, true)
	g.reject(peek)
	g.reject(zoneInput{Op: "unsent", ID: first})
	if g.z.unsentCount() != 0 || g.z.legacyV36 || !bytes.Equal(original, nativeJSON(g.z.history.Events)) {
		t.Fatal("changed a historical failure or kept legacy delivery rules")
	}
	h.Events = h.Events[:2]
	g, err = replayConnectionHistory(t, h)
	if err != nil {
		t.Fatal(err)
	}
	g.restart()
	expectDrain(g, bad, "failed", true, 0)
	g.restart()
	g.send(zoneInput{Op: "unsent", ID: first}, "unsent")
	if g.z.history.Events[2].Revision != zoneRevision || !bytes.Equal(nativeJSON(h.Events), nativeJSON(g.z.history.Events[:2])) {
		t.Fatal("lost historical prefix or new revision")
	}
	g.send(peek, "notice")
	g.z.history.Events[3].Revision = 36
	if _, err := replayConnectionHistory(t, g.z.history); err == nil {
		t.Fatal("accepted downgrade after v37 event")
	}
}

func TestNativeFailureOldBackupAndProjection(t *testing.T) {
	g, err := loadRetrySeed(t, nativeFailureSeed())
	if err != nil {
		t.Fatal(err)
	}
	const key = nativeRoot + "sendq.json"
	legacy, err := g.z.hostFiles(true)
	if err != nil {
		t.Fatal(err)
	}
	var old []byte
	for k, v := range legacy {
		if strings.HasSuffix(k, "/"+key) {
			old = v
		}
	}
	if bytes.Count(old, []byte(`"kind":"notice"`)) != 2 {
		t.Fatalf("lost old normalized backup projection: %s", old)
	}
	g = hostCycle(t, g, true)
	current := turnsSnapshot(g)
	if bytes.Count(current[key], []byte(`"kind":"notice"`)) != 1 {
		t.Fatal("did not recover the untyped row from history")
	}
	m, err := readNativeIndex(current)
	if err != nil {
		t.Fatal(err)
	}
	current[key] = old
	delete(current, "snapshot.json")
	m.seal(current)
	g = failureLoad(t, current)
	peek := zoneInput{Op: "dispatch-peek"}
	bad := deliveryObservation(g.send(peek, "notice"), 0, wxbridge.ChatEvidence{Title: "其他会话"})
	expectDrain(g, bad, "retry", false, 0)
	expectDrain(g, bad, "failed", true, 0)
	g.reject(zoneInput{Op: "unsent", ID: bad.ID})
	if g.z.unsentCount() != 0 {
		t.Fatal("guessed a plain answer from an older explicit notice")
	}
}
