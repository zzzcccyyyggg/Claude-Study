package main

import (
	"errors"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func nativeTreeSelection(t *testing.T, mixed bool) (*collectionFlow, *zoneTurn) {
	t.Helper()
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	nativeConnection(f, `{"outAuto":true}`, "")
	sent, paths := multiGetSource(f, "claude", []string{"乙/一.txt", "乙/子目录/一.txt"}, []string{"first", "nested"})
	if len(f.z.dispatch.notes) > 0 {
		notice := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
		if notice["kind"] != "ack" || notice["to"] != "主控" {
			t.Fatal("unexpected early notification")
		}
		f.send(zoneInput{Op: "ack", ID: notice["id"].(string)}, "ack")
	}
	f.send(pcObservation(sent, "get", "-r", path.Dir(paths[0]), pcOutDir), "pc-get")
	if mixed {
		// The selected file and a private copy share the same station
		// source. ZIP's original member count must not double count it.
		f.send(pcObservation(sent, "get", paths[0], pcOutDir+"单独.txt"), "pc-get")
	}
	turn := f.z.turns[sent["id"].(string)]
	if len(turn.treeFiles) != 2 || string(turn.treeFiles[pcOutDir+"乙/一.txt"].Data) != "first" ||
		string(turn.treeFiles[pcOutDir+"乙/子目录/一.txt"].Data) != "nested" || (turn.output != nil) != mixed {
		t.Fatal("incorrect private selection")
	}
	return f, turn
}

func checkNativePCTree(g *collectionFlow, original *zoneTurn) row {
	g.t.Helper()
	g.restart()
	rows := g.send(zoneInput{Op: "assistant-status", Mode: "collect"}, "assistant-status")["items"].([]row)
	if len(rows) != 1 || rows[0]["next"] != "wait" || rows[0]["can_compute"] != false || rows[0]["has_result"] != true || rows[0]["origin"] == nil {
		g.t.Fatal("expected one completed result without a new grant")
	}
	sent := rows[0]
	v := g.z.turns[sent["id"].(string)]
	if v == nil || !v.treeDetached || v.stationJobID != original.stationJobID || v.stationSlot != original.stationSlot ||
		v.work != original.work || v.peer != original.peer || v.thread != original.thread || v.agent != original.agent ||
		!reflect.DeepEqual(v.treeFiles, original.treeFiles) || !slices.Equal(v.zipSources, original.zipSources) ||
		len(g.z.slots) > 0 || len(g.z.jobOwners) > 0 || len(g.z.offers) > 0 || v.job != nil || v.upload != nil || !validPCTreeFiles(v) {
		g.t.Fatal("restored different files, recipient or active station")
	}
	g.reject(pcObservation(sent, "get", v.treeFiles[pcOutDir+"乙/一.txt"].Source, pcOutDir+"再次.txt"))
	g.reject(pcObservation(sent, "run", "自检"))
	g.reject(zoneInput{Op: "dispatch-peek"})
	return sent
}

func TestPCTreeNativePrivate(t *testing.T) {
	f, v := nativeTreeSelection(t, false)
	bridge := turnsSnapshot(f)
	for name := range bridge {
		if strings.HasPrefix(name, nativeOutputRoot) {
			t.Fatal("private path became a transfer entry")
		}
	}
	for _, kind := range []string{"host", "bridge"} {
		t.Run(kind, func(t *testing.T) {
			var g *collectionFlow
			if kind == "host" {
				g = hostCycle(t, f, false)
			} else {
				g = nativeStoreFlow(t, nativeFresh(t, bridge))
			}
			checkNativePCTree(g, v)
			// Repeat without the source session or any station workers.
			h := hostCycle(t, g, false)
			sent := checkNativePCTree(h, v)
			finishGet(h, sent["id"].(string))
			msg := h.send(zoneInput{Op: "dispatch-peek"}, "outbox")
			if msg["to"] != "主控" || msg["attachment"] != nil || msg["file"] != nil || len(h.z.offers) != 0 {
				t.Fatal("unexpected private tree delivery")
			}
			h.send(zoneInput{Op: "ack", ID: msg["id"].(string)}, "ack")
			h.restart()
			h.reject(zoneInput{Op: "dispatch-peek"})
		})
	}
}

func TestPCTreeNativeMixed(t *testing.T) {
	f, v := nativeTreeSelection(t, true)
	original := f.send(zoneInput{Op: "assistant-status", Mode: "collect"}, "assistant-status")["items"].([]row)[0]
	f.send(pcObservation(original, "get", v.treeFiles[pcOutDir+"乙/子目录/一.txt"].Source, pcOutDir+"独立.txt"), "pc-get")
	g := hostCycle(t, f, false)
	sent := checkNativePCTree(g, v)
	if out := turnsSnapshot(g); string(out[nativeOutputRoot+"单独.txt"]) != "first" || out[nativeOutputRoot+"一.txt"] != nil {
		t.Fatal("wrong flat selection")
	}
	finishGet(g, sent["id"].(string))
	h := hostCycle(t, g, false)
	h.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	for _, want := range []struct{ action, name, body string }{
		{"outbox", "单独.txt", "first"}, {"notice", "独立.txt", "nested"},
	} {
		item := h.send(zoneInput{Op: "dispatch-peek"}, want.action)
		file, ok := item["attachment"].(*labFile)
		if item["to"] != "主控" || !ok || file.Name != want.name || string(file.Data) != want.body {
			t.Fatal("wrong final owner or content")
		}
		h.send(zoneInput{Op: "ack", ID: item["id"].(string)}, "ack")
		h.restart()
	}
	h.reject(zoneInput{Op: "dispatch-peek"})
}

func TestPCTreeNativeBinding(t *testing.T) {
	f, v := nativeTreeSelection(t, true)
	tree := turnsSnapshot(f)
	if _, err := handoffGuardImport(t, tree); err != nil {
		t.Fatal(err)
	}
	moved := handoffGuardCopy(t, tree)
	moved.tree[nativeRoot+"peers/2/queue/claude.json"] = moved.tree[handoffGuardQueue]
	moved.tree[handoffGuardQueue] = []byte("[]")
	moved.tree[secondTurns] = moved.tree[rootTurns]
	delete(moved.tree, rootTurns)
	moved.link.Slot, moved.link.Thread = "2", "ext-claude-2"
	moved.index.Tasks[moved.item.ID] = moved.link
	if _, err := handoffGuardImport(t, moved.reseal()); err == nil {
		t.Fatal("private selection followed a different contact")
	}
	for _, tc := range []struct {
		name string
		edit func(*nativePCTree)
	}{
		{"stale-binding", func(r *nativePCTree) { r.Files[1].Data[0] ^= 1 }},
		{"missing-source", func(r *nativePCTree) { r.TopSources = nil }},
		{"other-job", func(r *nativePCTree) { r.Job = "another" }},
		{"foreign-member", func(r *nativePCTree) { r.Files[1].Source = "成果/unpacked-other/一.txt" }},
		{"escape", func(r *nativePCTree) { r.Files[0].Path = "../一.txt" }},
		{"flat", func(r *nativePCTree) { r.Files[0].Path = pcOutDir + "一.txt" }},
		{"duplicate", func(r *nativePCTree) { r.Files[0].Path = r.Files[1].Path }},
		{"different-copy", func(r *nativePCTree) { r.Files[0].Data = []byte("other") }},
		{"mixed-kind", func(r *nativePCTree) { r.Files[1].Path = pcOutDir + "单独.txt/一.txt" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := handoffGuardCopy(t, tree)
			tc.edit(e.link.Result.Tree)
			if tc.name != "stale-binding" {
				e.link.Result.Binding = f.z.resultBinding(v, e.item, e.link)
			}
			if _, err := handoffGuardImport(t, e.reseal()); err == nil {
				t.Fatal("invalid private selection accepted")
			}
		})
	}
}

func TestPCTreeNativeAuthority(t *testing.T) {
	f, v := nativeTreeSelection(t, false)
	f.z.legacyV27 = true
	if _, err := f.z.nativeSnapshot(); err == nil {
		t.Fatal("old version accepted a private tree")
	}
	f.z.legacyV27 = false
	f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "mode")
	g := hostCycle(t, f, false)
	if g.z.wechat.Mode() != "manual" {
		t.Fatal("paused bridge resumed during import")
	}
	g.reject(zoneInput{Op: "assistant-status", Mode: "collect"})
	g.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 2}, "mode")
	sent := checkNativePCTree(g, v)
	g.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	if items := g.send(zoneInput{Op: "assistant-status", Mode: "collect"}, "assistant-status")["items"].([]row); len(items) != 0 {
		t.Fatal("private result still visible after revoking file access")
	}
	g.reject(zoneInput{Op: "assistant", ID: sent["id"].(string), Assistant: &assistantInput{UseResult: true}})
	if _, err := g.z.nativeSnapshot(); err == nil {
		t.Fatal("tree migrated after revocation")
	}
	g.send(zoneInput{Op: "file-link"}, "file-link")
	checkNativePCTree(hostCycle(t, g, false), v)
}

func TestPCTreeNativeCapacity(t *testing.T) {
	f := collectionStart(t, false)
	sent, paths := multiGetSource(f, "claude", []string{"目录/长.txt"}, []string{strings.Repeat("ab\n", 140000)})
	f.send(pcObservation(sent, "get", "-r", path.Dir(paths[0]), "资料"), "pc-get")
	if _, err := f.z.hostFiles(false); !errors.Is(err, errHistoryCapacity) {
		t.Fatal("expected explicit refusal of oversized index", err)
	}
	g := hostCycle(t, f, true)
	v := g.z.turns[sent["id"].(string)]
	if v == nil || len(v.treeFiles["资料/长.txt"].Data) != 420000 || len(g.z.slots) != 0 {
		t.Fatal("full backup lost private data or started a worker")
	}
}
