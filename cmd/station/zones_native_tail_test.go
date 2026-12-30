package main

import (
	"strings"
	"testing"
	"wscompute/wxbridge"
)

func tailStart(t *testing.T, auto bool) (*collectionFlow, row, []string) {
	t.Helper()
	f := completedFlow(t, auto)
	parts := completedBatch(f, []string{"首件.txt", "末件.txt"}, []string{"待发甲", "待发乙"})
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	item := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	return f, item, parts
}
func tailConfirm(f *collectionFlow, item row, parts []string) {
	f.t.Helper()
	for i, p := range parts {
		expectDrain(f, deliveryObservation(item, i, deliveryTextSeen("主控", p)), "sent", false, 1500)
		if _, err := f.z.nativeSnapshot(); err == nil {
			f.t.Fatal("lost pacing")
		}
		f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
		if i+1 < len(parts) {
			if tree, err := f.z.nativeSnapshot(); err != nil {
				f.t.Fatal("cannot carry remaining text", err)
			} else if m, e := readNativeIndex(tree); e != nil || len(m.Partials) != 1 || m.Partials[0].Count != len(parts)-i-1 {
				f.t.Fatal("detached unconfirmed text from file grant")
			}
		}
	}
	f.restart()
}

func TestNativeTailRoundTrip(t *testing.T) {
	for _, auto := range []bool{false, true} {
		f, item, parts := tailStart(t, auto)
		tailConfirm(f, item, parts)
		tree, err := f.z.nativeSnapshot()
		if err != nil {
			t.Fatal(auto, err)
		}
		rows, err := nativeList[nativeReply](tree[completedSendq], 256)
		if err != nil || len(rows) != 2 {
			t.Fatal("wrong tail length", err, len(rows))
		}
		names := []string{"首件.txt", "末件.txt"}
		for i, r := range rows {
			if r.To != "主控" || r.Times != nil || auto && r.Kind != "file" || !auto && r.Kind != "output" || !strings.Contains(r.Text, names[i]) {
				t.Fatal("wrong type, order or owner", r)
			}
		}
		for _, g := range []*collectionFlow{nativeStoreFlow(t, nativeFresh(t, tree)), hostCycle(t, f, false)} {
			peek := zoneInput{Op: "dispatch-peek"}
			for i, name := range names {
				g.restart()
				p := g.send(peek, "notice")
				if p["to"] != "主控" || p["kind"] != "output" {
					t.Fatal(p)
				}
				if auto {
					if a := p["attachment"].(*labFile); a.Name != name || string(a.Data) != []string{"待发甲", "待发乙"}[i] {
						t.Fatal("changed staged file")
					}
				} else if !strings.Contains(p["parts"].([]string)[0], name) {
					t.Fatal("missing offer")
				}
				g.send(zoneInput{Op: "ack", ID: p["id"].(string)}, "ack")
			}
			g = hostCycle(t, g, false)
			g.reject(peek)
			if !auto {
				other := dispatchMsg("foreign", "/取 首件.txt")
				other.Message.Title = "乙方"
				if g.send(other, "reply")["attachment"] != nil {
					t.Fatal("wrong owner")
				}
				claim := g.send(dispatchMsg("claim", "/取 首件.txt"), "reply")
				if a := claim["attachment"].(*labFile); a.Name != "首件.txt" || string(a.Data) != "待发甲" {
					t.Fatal("wrong file")
				}
				g.restart()
				if g.send(dispatchMsg("repeat", "/取 首件.txt"), "reply")["attachment"] != nil {
					t.Fatal("second claim")
				}
			}
		}
	}
}

func TestNativeTailUncertain(t *testing.T) {
	f, item, parts := tailStart(t, true)
	uncertain := wxbridge.ChatEvidence{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true}, {}}}
	expectDrain(f, deliveryObservation(item, 0, uncertain), "unsure", false, 1500)
	f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
	expectDrain(f, deliveryObservation(item, 1, deliveryTextSeen("主控", parts[1])), "sent", false, 1500)
	f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
	if _, err := f.z.nativeSnapshot(); err == nil {
		t.Fatal("lost uncertainty")
	}
	if _, err := f.z.hostFiles(false); err == nil {
		t.Fatal("host lost uncertainty")
	}
	g := hostCycle(t, f, true)
	p := g.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if len(p["parts"].([]string)) != 0 || p["attachment"].(*labFile).Name != "首件.txt" {
		t.Fatal("backup lost original cursor")
	}
}
func TestNativeTailNoStaleOffer(t *testing.T) {
	f, item, parts := tailStart(t, false)
	tailConfirm(f, item, parts)
	for i := range f.z.offers {
		a := &f.z.offers[i]
		if a.file.Name != "首件.txt" {
			continue
		}
		for _, bad := range []string{"乙方", ""} {
			a.peer = bad
			if _, err := f.z.nativeSnapshot(); err == nil {
				t.Fatal("wrong binding")
			}
		}
		a.peer = "主控"
		old := a.file.Data
		a.file.Data = []byte("待发丙")
		if _, err := f.z.nativeSnapshot(); err == nil {
			t.Fatal("same-length replacement")
		}
		a.file.Data = old
		a.at = a.at.AddDate(0, 0, -1)
		if _, err := f.z.nativeSnapshot(); err == nil {
			t.Fatal("expired")
		}
		f.z.offers = nil
		if _, err := f.z.nativeSnapshot(); err == nil {
			t.Fatal("missing offer")
		}
		return
	}
	t.Fatal("missing fixture")
}

func TestNativeTailDiagnosticPrivacy(t *testing.T) {
	z, s := restartSession(t, t.TempDir())
	defer s.Close()
	const sample = "密码=「示例文」"
	if !restrictedContent([]byte(sample)) || !sensitiveEvent(restartMessage("private", sample)) {
		t.Fatal("short quoted assignment not recognized")
	}
	d := &diagRequest{Redact: &wxbridge.RedactRequest{Texts: []string{sample}}}
	if _, err := z.event(t.Context(), zoneInput{Op: "diagnose", Diagnostic: d}); err != errHistorySensitive {
		t.Fatal("persisted a restricted sample", err)
	}
	d.Redact.Texts = []string{"普通样本"}
	if _, err := z.event(t.Context(), zoneInput{Op: "diagnose", Diagnostic: d}); err != nil {
		t.Fatal(err)
	}
	if len(z.history.Events) != 0 {
		t.Fatal("diagnostic recorded")
	}
}
