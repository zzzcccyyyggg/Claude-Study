package main

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

func threePartFixture(t *testing.T, auto bool) (*collectionFlow, row, []string, wxbridge.BridgeTree) {
	t.Helper()
	f := completedFlow(t, auto)
	text := "首段仅此一次。" + strings.Repeat("按指定顺序核对。", 415) + "请核对末段。"
	parts := completedBatchWithText(f, []string{"首件.txt", "末件.txt"}, []string{"待发甲", "待发乙"}, text, 3)
	// Move the finished but unscanned answer through a native directory.
	g := nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))
	g.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	out := g.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if shown := out["parts"].([]string); len(shown) < len(parts) || !slices.Equal(shown[:len(parts)], parts) {
		t.Fatal("changed three-part answer")
	}
	return g, out, parts, turnsSnapshot(g)
}

func TestNativePartialThreeParts(t *testing.T) {
	for _, auto := range []bool{true, false} {
		t.Run(fmt.Sprintf("outAuto=%t", auto), func(t *testing.T) {
			f, item, parts, tree := threePartFixture(t, auto)
			index, err := readNativeIndex(tree)
			if err != nil || len(index.Partials) != 1 || index.Partials[0].Count != 3 {
				t.Fatal("missing three-part attachment binding", err)
			}
			checkPartialOrder(t, nativeStoreFlow(t, nativeFresh(t, tree)), auto, parts)
			expectDrain(f, deliveryObservation(item, 0, deliveryTextSeen("主控", parts[0])), "sent", false, 1500)
			f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
			f.restart()
			suffix := turnsSnapshot(f)
			next, err := readNativeIndex(suffix)
			if err != nil || len(next.Partials) != 1 || next.Partials[0].Count != 2 || bytes.Contains(suffix[completedSendq], []byte("首段仅此一次")) {
				t.Fatal("first part was repeated or lost the attachment", err)
			}
			all, err := nativeList[nativeReply](tree[completedSendq], 256)
			if err != nil || len(all) != 5 {
				t.Fatal("three answer rows and two file rows expected", err)
			}
			if !bytes.Equal(nativeJSON(all[1:]), suffix[completedSendq]) {
				t.Fatal("confirmed part changed remaining IDs or order")
			}
			checkPartialOrder(t, hostCycle(t, f, false), auto, parts[1:])
		})
	}
}

func TestNativePartialThreePartsRejectWrongBatch(t *testing.T) {
	for _, auto := range []bool{true, false} {
		_, _, _, tree := threePartFixture(t, auto)
		for _, change := range []string{"fourth", "gap", "reordered", "wrong owner", "wrong file", "wrong count"} {
			m, err := readNativeIndex(tree)
			if err != nil || len(m.Partials) != 1 {
				t.Fatal(err)
			}
			items, err := nativeList[nativeReply](tree[completedSendq], 256)
			if err != nil || len(items) != 5 {
				t.Fatal("bad test fixture", err)
			}
			switch change {
			case "fourth":
				extra := items[2]
				extra.ID += "-extra"
				items = slices.Insert(items, 3, extra)
				m.Partials[0].Count = 4
				p := &nativePartial{tail: items[4].ID}
				links := make(map[string]*nativePartial)
				for _, item := range items[:4] {
					links[item.ID] = p
				}
				if indexPartialRows(&nativeIndex{}, items, links) == nil {
					t.Fatal("export accepted four text segments")
				}
			case "gap":
				items = slices.Delete(items, 1, 2)
			case "reordered":
				items[1], items[2] = items[2], items[1]
			case "wrong owner":
				items[1].To = "乙方"
			case "wrong file":
				items[3], items[4] = items[4], items[3]
			case "wrong count":
				m.Partials[0].Count = 2
			}
			copyTree := maps.Clone(tree)
			copyTree[completedSendq] = nativeJSON(items)
			delete(copyTree, "snapshot.json")
			m.seal(copyTree)
			if _, err := handoffGuardImport(t, copyTree); err == nil {
				t.Fatal("import accepted a changed batch", auto, change)
			}
		}
	}
}

// Projection-only directories must bind both the unsent segments and
// the next staged file without retaining any confirmed text.
func partialFixture(t *testing.T, auto, started bool) (*collectionFlow, wxbridge.BridgeTree, []string) {
	t.Helper()
	f, item, parts := tailStart(t, auto)
	if started {
		expectDrain(f, deliveryObservation(item, 0, deliveryTextSeen("主控", parts[0])), "sent", false, 1500)
		if _, err := f.z.nativeSnapshot(); err == nil {
			t.Fatal("lost in-flight pacing")
		}
		f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
	}
	tree, err := f.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	m, err := readNativeIndex(tree)
	if err != nil || len(m.Partials) != 1 {
		t.Fatal("missing binding", err)
	}
	if started {
		for _, raw := range tree {
			if strings.Contains(string(raw), "以下为整理结果。") {
				t.Fatal("confirmed text retained")
			}
		}
		parts = parts[1:]
	}
	if m.Partials[0].Count != len(parts) || m.Partials[0].Name != "首件.txt" {
		t.Fatal(m.Partials)
	}
	return f, tree, parts
}

func TestNativePartialAttachmentOrder(t *testing.T) {
	for _, auto := range []bool{false, true} {
		for _, started := range []bool{false, true} {
			f, tree, parts := partialFixture(t, auto, started)
			for _, g := range []*collectionFlow{nativeStoreFlow(t, nativeFresh(t, tree)), hostCycle(t, f, false)} {
				checkPartialOrder(t, g, auto, parts)
			}
		}
	}
}

func checkPartialOrder(t *testing.T, g *collectionFlow, auto bool, parts []string) {
	t.Helper()
	peek := zoneInput{Op: "dispatch-peek"}
	var previous string
	for i, text := range parts {
		g.restart()
		p := g.send(peek, "notice")
		if p["to"] != "主控" || p["kind"] != "answer" || !slices.Equal(p["parts"].([]string), []string{text}) {
			t.Fatal("wrong remainder", auto, len(parts), i)
		}
		if previous != "" {
			g.reject(zoneInput{Op: "ack", ID: previous})
		}
		g.send(zoneInput{Op: "file-unlink"}, "file-unlink")
		g.reject(peek)
		g.reject(zoneInput{Op: "ack", ID: p["id"].(string)})
		g.send(zoneInput{Op: "file-link"}, "file-link")
		p = g.send(peek, "notice")
		expectDrain(g, deliveryObservation(p, 0, deliveryTextSeen("主控", text)), "sent", true, 1500)
		if _, e := g.z.nativeSnapshot(); e == nil {
			t.Fatal("lost restored pacing")
		}
		g.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
		g = hostCycle(t, g, false)
		previous = p["id"].(string)
	}
	for j, name := range []string{"首件.txt", "末件.txt"} {
		p := g.send(peek, "notice")
		if p["kind"] != "output" || p["to"] != "主控" {
			t.Fatal(p)
		}
		g.reject(zoneInput{Op: "ack", ID: previous})
		if auto {
			a := p["attachment"].(*labFile)
			if a.Name != name || string(a.Data) != []string{"待发甲", "待发乙"}[j] {
				t.Fatal("wrong attachment")
			}
		} else if !strings.Contains(p["parts"].([]string)[0], name) {
			t.Fatal("wrong prompt")
		}
		previous = p["id"].(string)
		g.send(zoneInput{Op: "ack", ID: previous}, "ack")
	}
	g.restart()
	g.reject(peek)
}

func TestNativePartialInvalidBinding(t *testing.T) {
	for _, auto := range []bool{false, true} {
		_, tree, _ := partialFixture(t, auto, true)
		edits := map[string]func(*nativeIndex, []nativeReply){
			"no index":       func(m *nativeIndex, r []nativeReply) { m.Partials = nil },
			"slot":           func(m *nativeIndex, r []nativeReply) { m.Partials[0].Slot = "2" },
			"range":          func(m *nativeIndex, r []nativeReply) { m.Partials[0].Start = int(^uint(0) >> 1) },
			"count":          func(m *nativeIndex, r []nativeReply) { m.Partials[0].Count = 0 },
			"overlap":        func(m *nativeIndex, r []nativeReply) { m.Partials = append(m.Partials, m.Partials[0]) },
			"text":           func(m *nativeIndex, r []nativeReply) { r[0].Text += "!" },
			"peer":           func(m *nativeIndex, r []nativeReply) { r[0].To = "乙方" },
			"target":         func(m *nativeIndex, r []nativeReply) { r[0].Target = "codex" },
			"tail recipient": func(m *nativeIndex, r []nativeReply) { r[1].To = "乙方" },
			"tail order":     func(m *nativeIndex, r []nativeReply) { r[1], r[2] = r[2], r[1] },
			"digest":         func(m *nativeIndex, r []nativeReply) { m.Partials[0].SHA256 = digestFile([]byte("待发乙")) },
		}
		for label, change := range edits {
			m, _ := readNativeIndex(tree)
			cp := maps.Clone(tree)
			r, e := nativeList[nativeReply](cp[completedSendq], 256)
			if e != nil || len(r) != 3 {
				t.Fatal(e, len(r))
			}
			change(m, r)
			cp[completedSendq] = nativeJSON(r)
			delete(cp, "snapshot.json")
			m.seal(cp)
			z, err := newZones()
			if err != nil {
				t.Fatal(err)
			}
			z.now = m.At
			err = z.loadBridgeSeed(&bridgeSeed{Files: cp})
			z.close()
			if err == nil {
				t.Fatal(auto, label)
			}
		}
	}
}

func TestNativePartialUncertainAfterImport(t *testing.T) {
	_, tree, _ := partialFixture(t, true, true)
	g := nativeStoreFlow(t, nativeFresh(t, tree))
	p := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
	observed := wxbridge.ChatEvidence{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true}, {}}}
	expectDrain(g, deliveryObservation(p, 0, observed), "unsure", true, 1500)
	g.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
	g.restart()
	if _, err := g.z.nativeSnapshot(); err == nil {
		t.Fatal("uncertain delivery became confirmed")
	}
	if _, err := g.z.hostFiles(false); err == nil {
		t.Fatal("host lost uncertainty")
	}
	_ = hostCycle(t, g, true)
}

func TestNativePartialClaimBeforePrompt(t *testing.T) {
	for _, expired := range []bool{false, true} {
		f, _, parts := partialFixture(t, false, true)
		for i := range f.z.offers {
			if f.z.offers[i].file.Name == "首件.txt" {
				f.z.offers[i].multi = false
			}
		}
		tree, err := f.z.nativeSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		g := nativeStoreFlow(t, nativeFresh(t, tree))
		if expired {
			for range 24 {
				g.send(zoneInput{Op: "advance", Seconds: 3600}, "flushed")
			}
		} else {
			r := g.send(dispatchMsg("early", "/取 首件.txt"), "reply")
			if a, ok := r["attachment"].(*labFile); !ok || string(a.Data) != "待发甲" {
				t.Fatal("missing early claim")
			}
		}
		g.restart()
		peek := zoneInput{Op: "dispatch-peek"}
		g.send(zoneInput{Op: "file-unlink"}, "file-unlink")
		g.reject(peek)
		g.send(zoneInput{Op: "file-link"}, "file-link")
		p := g.send(peek, "notice")
		if !slices.Equal(p["parts"].([]string), parts) {
			t.Fatal("remaining answer lost its owner")
		}
		g.send(zoneInput{Op: "ack", ID: p["id"].(string)}, "ack")
		if expired {
			g.reject(peek)
		} else if v := g.send(peek, "notice"); !strings.Contains(v["parts"].([]string)[0], "末件.txt") {
			t.Fatal("stale claim prompt", v)
		}
	}
}
