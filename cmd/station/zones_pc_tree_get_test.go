package main

import (
	"bytes"
	"path"
	"slices"
	"testing"
	"time"

	"wscompute/station"
	"wscompute/wxbridge"
)

func TestPCTreeReplace(t *testing.T) {
	f := collectionStart(t, false)
	sent, paths := multiGetSource(f, "codex", []string{"A/x.txt", "B/x.txt", "other.txt"}, []string{"first", "updated", "idle"})
	id := sent["id"].(string)
	get := func(i int, flag string) zoneInput {
		return pcObservation(sent, "get", flag, path.Dir(paths[i]), "data/transfer/out")
	}
	f.send(pcObservation(sent, "get", paths[2], "data/transfer/out"), "pc-get")
	f.send(get(0, "-r"), "pc-get")
	turn := f.z.turns[id]
	if len(turn.members) != 2 {
		t.Fatal("flat selection missing")
	}
	stamp := turn.members[1].item.ModifiedNS
	f.send(zoneInput{Op: "advance", Seconds: 5}, "flushed")
	kept := f.send(get(1, "-r"), "pc-get")["files"].([]row)[0]
	if kept["state"] != "kept" || kept["sha256"] != digestFile([]byte("first")) || len(kept["requests"].([]string)) != 0 || turn.members[1].item.ModifiedNS != stamp {
		t.Fatal(kept)
	}
	done := f.send(get(1, "-rf"), "pc-get")["files"].([]row)[0]
	if done["state"] != "done" || done["sha256"] != digestFile([]byte("updated")) ||
		turn.members[0].item.ModifiedNS != stamp || turn.members[1].item.ModifiedNS != stamp+int64(5*time.Second) {
		t.Fatal(done)
	}
	if !slices.Equal(turn.zipSources, []string{paths[2], paths[1]}) {
		t.Fatal(turn.zipSources)
	}
	g := hostCycle(t, f, true)
	raw := wxbridge.BridgeTree{}
	if g.z.copyResultFiles(raw, g.z.turns[id], &nativeResult{}) != nil ||
		string(raw[nativeOutputRoot+"x.txt"]) != "updated" || string(raw[nativeOutputRoot+"other.txt"]) != "idle" {
		t.Fatal("bad replay")
	}
}

func TestPCTreeMixedHistory(t *testing.T) {
	f := collectionStart(t, false)
	sent, paths := multiGetSource(f, "codex", []string{"album/a.txt", "album/next/b.txt"}, []string{"first", "second"})
	h := f.z.history
	for j := range h.Events {
		h.Events[j].Revision = 27
	}
	q := pcObservation(sent, "get", "-r", path.Dir(paths[0]), "data/transfer/out")
	f.send(q, "pc-get")
	f.send(q, "pc-get")
	first, last := &h.Events[len(h.Events)-2], &h.Events[len(h.Events)-1]
	if last.Outcome.Job.Status != nil || last.Outcome.Members[0].File != nil || last.Outcome.Members[1].File != nil {
		t.Fatal("retained downloads were charged again")
	}
	if _, e := replayConnectionHistory(t, h); e != nil {
		t.Fatal(e)
	}
	bad := func(reason string) {
		t.Helper()
		if _, e := replayConnectionHistory(t, h); e == nil {
			t.Fatal("accepted " + reason)
		}
	}
	first.Revision = 27
	bad("tree in old history")
	first.Revision = zoneRevision
	last.Revision = 27
	bad("version downgrade")
	last.Revision = zoneRevision
	entry := &first.Outcome.Tree.Lists[0][1]
	saved := *entry
	for _, name := range []string{"a.txt", "../b.txt", "next/../b.txt", "next/other.txt", "next/b.txt/"} {
		entry.Path = name
		bad("altered path")
	}
	*entry = saved
	entry.Size++
	bad("different size")
	*entry = saved
	last.Outcome.Members[0].State = "skipped"
	bad("skip with positive size")
	last.Outcome.Members[0].State = "kept"
	last.Outcome.Tree.Job = "bad"
	bad("different job")
}

func TestPCTreeAtomic(t *testing.T) {
	f := collectionStart(t, false)
	data := bytes.Repeat([]byte("a"), station.InlineBytes+2)
	sent, paths := multiGetSource(f, "codex", []string{"ready/a.txt", "extra/large.txt", "ready/b.txt/c.txt"}, []string{"one", string(data), "two"})
	q := pcObservation(sent, "get", "-r", path.Dir(paths[0]), "data/transfer/out")
	f.send(q, "pc-get")
	turn := f.z.turns[q.ID]
	before := len(f.z.history.Events)
	f.reject(pcObservation(sent, "get", paths[1], pcOutDir+"b.txt"))
	if len(f.z.history.Events) != before {
		t.Fatal("invalid selection persisted")
	}
	for _, q := range []zoneInput{
		pcObservation(sent, "get", "-rf", path.Dir(paths[1]), pcOutDir+"a.txt"),
		pcObservation(sent, "get", "-r", path.Dir(paths[0]), path.Dir(paths[1]), "missing/"),
	} {
		r := f.send(q, "pc-get")
		if r["exit_code"] != 1 || r["stderr"] == nil || len(r["files"].([]row)) != 0 {
			t.Fatal(r)
		}
	}
	if len(f.z.history.Events) != before+2 || turn.output == nil || turn.output.Name != "a.txt" || len(turn.treeFiles) != 1 {
		t.Fatal("rejected write changed selection")
	}
	large := f.send(pcObservation(sent, "get", "-r", path.Dir(paths[1]), "work"), "pc-get")
	if !bytes.Equal(turn.treeFiles["work/large.txt"].Data, data) ||
		!slices.Equal(large["files"].([]row)[0]["requests"].([]string), []string{"get", "xfer.pc", "want", "sum"}) {
		t.Fatal("partial block transfer")
	}
}

func TestPCTreeConfirmation(t *testing.T) {
	entries := []pcTreeEntry{{Path: "x.txt", Size: 2}, {Path: "skip.txt", Size: -1}}
	if !pcTreeFits(entries, pcGetConfirmation-2, "tree") || pcTreeFits(entries, pcGetConfirmation-1, "tree-f") || !pcTreeFits(entries, pcGetConfirmation, "tree-f-yes") {
		t.Fatal("wrong download confirmation boundary")
	}
}
