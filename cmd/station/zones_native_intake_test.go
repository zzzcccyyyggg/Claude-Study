package main

import (
	"testing"
	"time"

	"wscompute/wxbridge"
)

func intakeTree(t *testing.T, f *collectionFlow) wxbridge.BridgeTree {
	t.Helper()
	tree, e := f.z.nativeSnapshot()
	if e != nil {
		t.Fatal(e)
	}
	return tree
}

func TestNativeIntakeRetention(t *testing.T) {
	f := collectionStart(t, false)
	first := f.z.now
	f.send(inboundMsg("first", "old.txt", "sample", 0), "buffer")
	f.inFlush(1)
	f.send(inboundMsg("second", "new.txt", "new", 0), "buffer")
	f.send(dispatchMsg("caption", "@codex 核对材料"), "buffer")
	f = hostCycle(t, f, false)
	f.reject(sweepRequest("in", 1))
	if rows := f.inFlush(4); len(rows) != 1 || rows[0]["uploaded"] != 2 {
		t.Fatal(rows)
	}
	for range 23 {
		f.inFlush(3600)
	}
	f.inFlush(3595)
	f = nativeStoreFlow(t, nativeFresh(t, intakeTree(t, f)))
	if f.z.now.Sub(first) != 24*time.Hour || !f.z.inboxTimes["old.txt"].Equal(first) {
		t.Fatal("shifted inbox clock")
	}
	checkSweep(f, "in", 1, 0)
	f.inFlush(1)
	checkSweep(f, "in", 1, 1)
	f = hostCycle(t, f, false)
	if _, ok := f.z.inboxTimes["old.txt"]; ok || !f.z.inboxTimes["new.txt"].Equal(first.Add(time.Second)) {
		t.Fatal("lost mixed receipt state")
	}
	checkSweep(f, "in", 1, 0)
	f.inFlush(1)
	checkSweep(f, "in", 1, 1)
	f = nativeStoreFlow(t, nativeFresh(t, intakeTree(t, f)))
	f.restart()
	if f.z.inbox != nil {
		t.Fatal("swept inbox recreated")
	}
	id := f.z.queue.Pending()[0].ID
	files := f.z.turns[id].inputs
	if len(files) != 2 || string(files[0].Data) != "sample" || string(files[1].Data) != "new" {
		t.Fatal("turn lost input order or bytes")
	}
	if got := f.send(zoneInput{Op: "act", ID: id, Task: "ZIP打包"}, "completed"); got["task"] != "ZIP打包" {
		t.Fatal(got)
	}
}

func TestNativeIntakeReceiptDamage(t *testing.T) {
	f := collectionStart(t, false)
	const name = "note.txt"
	f.send(inboundMsg("one", name, "demo", 0), "buffer")
	tree := intakeTree(t, f)
	original := tree["snapshot.json"]
	for _, issue := range []string{"missing", "extra", "rebind", "future", "slot", "detached", "version"} {
		t.Run(issue, func(t *testing.T) {
			tree["snapshot.json"] = original
			m, err := readNativeIndex(tree)
			if err != nil || m.Version != 2 {
				t.Fatal("receipt format", err)
			}
			r := m.Receipts[name]
			switch issue {
			case "extra":
				m.Receipts["extra.txt"] = r
			case "future":
				r.Modified = m.At.Add(time.Second)
			case "slot":
				r.Slot = "99"
			case "detached":
				r.Detached = true
				r.Modified = time.Time{}
			case "version":
				m.Version = 1
			}
			r.Binding = r.binding(name, tree[nativeInput+name])
			if issue == "rebind" {
				r.Modified = r.Modified.Add(-time.Second)
			}
			m.Receipts[name] = r
			if issue == "missing" {
				delete(m.Receipts, name)
			}
			tree["snapshot.json"] = nativeJSON(m)
			z, e := newZones()
			if e != nil {
				t.Fatal(e)
			}
			defer z.close()
			z.now = m.At
			if z.loadBridgeSeed(&bridgeSeed{Files: tree}) == nil {
				t.Fatal("accepted damaged receipt")
			}
		})
	}
}

func TestNativeIntakeLegacy(t *testing.T) {
	f := collectionStart(t, false)
	f.send(inboundMsg("item", "sample.txt", "legacy", 0), "buffer")
	f.inFlush(1)
	tree := intakeTree(t, f)
	m, err := readNativeIndex(tree)
	if err != nil {
		t.Fatal(err)
	}
	m.Version, m.Receipts = 1, nil
	tree["snapshot.json"] = nativeJSON(m)
	f = nativeStoreFlow(t, nativeFresh(t, tree))
	if !f.z.inboxTimes["sample.txt"].Equal(m.At) {
		t.Fatal("old import did not use import time")
	}
	f.inFlush(1)
	f.send(inboundMsg("again", "sample.txt", "legacy", 0), "buffer")
	if !f.z.inboxTimes["sample.txt"].Equal(m.At) {
		t.Fatal("idempotent put extended retention")
	}
	if m, err = readNativeIndex(intakeTree(t, f)); err != nil || m.Version != 2 {
		t.Fatal("re-export missing receipt", err)
	}
}
