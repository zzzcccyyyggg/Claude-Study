package main

import (
	"archive/zip"
	"bytes"
	"slices"
	"testing"

	"wscompute/wxbridge"
)

func TestCompletedNamesBridge(t *testing.T) {
	completedNamesCycle(t, func(f *collectionFlow) *collectionFlow {
		g, err := handoffGuardImport(t, turnsSnapshot(f))
		if err != nil {
			t.Fatal(err)
		}
		g.restart()
		return g
	})
}

func TestCompletedNamesHost(t *testing.T) {
	completedNamesCycle(t, func(f *collectionFlow) *collectionFlow {
		return hostCycle(t, f, false)
	})
}

// The workspace directory and one-use offers share the same /取 namespace.
// A competing publication must not make a previously valid selector ambiguous.
func completedNamesCycle(t *testing.T, migrate func(*collectionFlow) *collectionFlow) {
	t.Helper()
	const name = "交付-A.zip"
	f := deferredFlow(t)
	d := deferredZIP(f, "claude", "原件.txt", "原私聊的算力站任务")
	original := d.download(f, name)
	f.send(assistCommand(d.id, "整理完成。"), "assistant")

	var replacement bytes.Buffer
	w := zip.NewWriter(&replacement)
	file, err := w.Create("新件.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write([]byte("另一次工作区发布")); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	put := directoryPut(name, replacement.String())
	alias := directoryPut("交付-a.zip", replacement.String())
	reserved := func(g *collectionFlow, phase string) {
		t.Helper()
		for _, q := range []zoneInput{put, alias} {
			if r, err := g.z.event(t.Context(), q); err == nil || r != nil {
				t.Fatalf("%s: competing publication %q was accepted", phase, q.Output.Name)
			}
		}
		if rows := g.send(directoryOp("list"), "workspace-output")["items"].([]row); len(rows) != 0 {
			t.Fatalf("%s: rejected publication changed the directory", phase)
		}
	}

	reserved(f, "before export")
	seed := directoryPut(name, replacement.String())
	seed.Output.Action = "seed"
	f.reject(seed)
	g := migrate(f)
	reserved(g, "before first peek")
	peek := zoneInput{Op: "dispatch-peek"}
	g.send(peek, "waiting")
	reserved(g, "waiting for stability")
	g.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	n := g.send(peek, "outbox")
	if n["to"] != "主控" || !slices.Contains(n["parts"].([]string), expectedOffer(name, len(original))) {
		t.Fatal("wrong offer or private contact")
	}
	reserved(g, "offered")
	g.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	reserved(g, "acknowledged")
	g = migrate(g)
	g.reject(peek)
	reserved(g, "re-imported")
	claim := g.send(dispatchMsg("claim-original", "/取 "+name), "reply")
	got, ok := claim["attachment"].(*labFile)
	if !ok || got.Name != name || !bytes.Equal(got.Data, original) || claim["to"] != "主控" {
		t.Fatal("lost the original private attachment")
	}
	g.restart()
	if again := g.send(dispatchMsg("no-second-claim", "/取 "+name), "reply"); again["attachment"] != nil {
		t.Fatal("claimed an offer twice")
	}
	// A receipt confirms the old delivery. It must neither reserve the
	// basename after collection nor mark a new publication as delivered.
	g.send(put, "workspace-output")
	if len(g.z.claims) != 1 || g.z.claims[0].retry != nil {
		t.Fatal("new publication left an older source available for retry")
	}
	g.send(zoneInput{Op: "verify-delivery", ID: claim["receipt"].(string), Delivery: []wxbridge.ChatEvidence{{
		Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}},
	}}}, "ack")
	g.restart()
	outputState(g, name, "pending")
}
