package main

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"wscompute/wxbridge"
)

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
				peek := zoneInput{Op: "dispatch-peek"}
				for i, text := range parts {
					g.restart()
					p := g.send(peek, "notice")
					if p["to"] != "主控" || p["kind"] != "answer" || !slices.Equal(p["parts"].([]string), []string{text}) {
						t.Fatal("wrong remainder", auto, started, i)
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
				}
				for j, name := range []string{"首件.txt", "末件.txt"} {
					p := g.send(peek, "notice")
					if p["kind"] != "output" || p["to"] != "主控" {
						t.Fatal(p)
					}
					if auto {
						a := p["attachment"].(*labFile)
						if a.Name != name || string(a.Data) != []string{"待发甲", "待发乙"}[j] {
							t.Fatal("wrong attachment")
						}
					} else if !strings.Contains(p["parts"].([]string)[0], name) {
						t.Fatal("wrong prompt")
					}
					g.send(zoneInput{Op: "ack", ID: p["id"].(string)}, "ack")
				}
				g.restart()
				g.reject(peek)
			}
		}
	}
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
