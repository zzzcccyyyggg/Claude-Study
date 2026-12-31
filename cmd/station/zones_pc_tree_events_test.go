package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

func treeObservation(sent row, events []pcTreeEvent, args ...string) zoneInput {
	q := pcObservation(sent, args...)
	q.PC.TreeEvents = events
	return q
}

func treeEventOutput(f *collectionFlow, turn *zoneTurn, name string) string {
	f.t.Helper()
	tree := wxbridge.BridgeTree{}
	if err := f.z.copyResultFiles(tree, turn, &nativeResult{}); err != nil {
		f.t.Fatal(err)
	}
	return string(tree[nativeOutputRoot+name])
}

func TestPCTreeEventTranslation(t *testing.T) {
	f := collectionStart(t, false)
	sent, paths := multiGetSource(f, "codex", []string{"src/a.txt", "src/b.txt", "src/c.txt"}, []string{"a", "b", "c"})
	dir := path.Dir(paths[0])
	events := []pcTreeEvent{{1, "write"}, {2, "failed"}, {3, "offline"}}
	q := treeObservation(sent, slices.Clone(events), "--站", "1", "get", "-rfy", dir, pcOutDir)
	raw, e := json.Marshal(q)
	if e != nil || !bytes.Contains(raw, []byte(`"tree_events":[{"index":1,"code":"write"},{"index":2,"code":"failed"},{"index":3,"code":"offline"}]`)) {
		t.Fatal(string(raw), e)
	}
	cmd, e := f.z.assistantPC(q)
	if e != nil || !validPCTreeRequest(cmd) || cmd.Op != "pc-get" || cmd.Mode != "tree-f-yes" || cmd.ID != q.ID || cmd.Slot != 1 || cmd.PC != nil || !slices.Equal(cmd.Params, []string{dir, pcOutDir}) || !slices.Equal(cmd.TreeEvents, events) {
		t.Fatal(cmd, e)
	}
	q.PC.TreeEvents[0].Code = "offline"
	if !slices.Equal(cmd.TreeEvents, events) {
		t.Fatal("normalized events alias the assistant observation")
	}
	if !validTreeEvents(nil) || !validTreeEvents([]pcTreeEvent{{maxPCMembers, "offline"}}) || !validTreeEvents(events) {
		t.Fatal("valid event list rejected")
	}
	for _, bad := range [][]pcTreeEvent{
		{}, {{0, "failed"}}, {{-1, "write"}}, {{maxPCMembers + 1, "offline"}},
		{{1, ""}}, {{1, "Failed"}}, {{2, "skip"}}, {{2, "write "}}, {{2, "failed"}, {2, "write"}},
		{{2, "write"}, {1, "failed"}}, {{1, "offline"}, {2, "write"}}, {{2, "offline"}, {3, "offline"}},
	} {
		q.PC.TreeEvents = bad
		input := cmd
		input.TreeEvents = bad
		if validTreeEvents(bad) || validPCTreeRequest(input) {
			t.Fatal("accepted invalid failure list", bad)
		}
		if _, err := f.z.assistantPC(q); err == nil {
			t.Fatal("translated invalid events", bad)
		}
	}
	n := len(f.z.history.Events)
	for _, argv := range [][]string{
		{"status"}, {"jobs"}, {"ls", dir}, {"du", dir}, {"get", paths[0], pcOutDir},
		{"get", paths[0], paths[1], pcOutDir}, {"put", "-r", "data/transfer/in", "素材/"},
		{"run", "自检"}, {"cancel", f.z.turns[q.ID].stationJobID},
	} {
		f.reject(treeObservation(sent, events, argv...))
	}
	// Direct normalized requests cannot bypass terminal ownership checks.
	f.reject(cmd)
	for _, change := range []func(*zoneInput){
		func(in *zoneInput) { in.ID = "other" },
		func(in *zoneInput) { in.PC.Thread = "ext-claude" },
		func(in *zoneInput) { in.PC.Handle = "foreign" },
		func(in *zoneInput) { in.PC.Origin = "other" },
		func(in *zoneInput) { in.PC.DeferGet = true },
		func(in *zoneInput) { in.TreeEvents = events },
		func(in *zoneInput) { in.Slot = 1 },
	} {
		in := treeObservation(sent, events, "get", "-r", dir, pcOutDir)
		change(&in)
		f.reject(in)
	}
	f.z.legacyV32 = true
	f.reject(treeObservation(sent, events, "get", "-r", dir, pcOutDir))
	if old, err := f.z.assistantPC(pcObservation(sent, "get", "-r", dir, pcOutDir)); err != nil || old.TreeEvents != nil || !validPCTreeRequest(old) {
		t.Fatal("ordinary legacy tree affected", old, err)
	}
	f.z.legacyV32 = false
	if len(f.z.history.Events) != n || len(f.z.turns[q.ID].members) != 0 {
		t.Fatal("invalid events mutated history or output")
	}
}

func TestPCTreeEventAcrossSources(t *testing.T) {
	f := collectionStart(t, false)
	sent, paths := multiGetSource(f, "codex", []string{"A/a.txt", "A/zero.txt", "B/b.txt", "B/c.txt", "B/d.txt"}, []string{"first", "", "second", "third", "fourth"})
	a, b := path.Dir(paths[0]), path.Dir(paths[2])
	f.send(pcObservation(sent, "get", "-r", a, pcOutDir), "pc-get")
	q := treeObservation(sent, []pcTreeEvent{{3, "write"}, {4, "failed"}}, "get", "-r", a, b, pcOutDir)
	turn := f.z.turns[q.ID]
	before := len(f.z.history.Events)
	// Indices span both lists, but retained, skipped and nonexistent
	// entries cannot acquire an artificial failure.
	for _, i := range []int{1, 2, 6} {
		f.reject(treeObservation(sent, []pcTreeEvent{{i, "failed"}}, "get", "-r", a, b, pcOutDir))
	}
	f.reject(treeObservation(sent, q.PC.TreeEvents, "--站", "2", "get", "-r", a, b, pcOutDir))
	if len(f.z.history.Events) != before || len(turn.treeFiles) != 1 {
		t.Fatal("invalid observation changed the selection")
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(q)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	r := f.send(q, "pc-get")
	rows := r["files"].([]row)
	if r["exit_code"] != 1 || len(rows) != 5 || !strings.Contains(r["stdout"].(string), "失败 2 个") || strings.HasSuffix(r["stdout"].(string), "\n") {
		t.Fatal(r)
	}
	for i, want := range []string{"kept", "skipped", "failed", "failed", "done"} {
		item := rows[i]
		if item["state"] != want || item["path"] != paths[i] {
			t.Fatal(i, item)
		}
		if want == "failed" {
			req := []string{}
			if i == 3 {
				req = []string{"get"}
			}
			if item["reason"] != q.PC.TreeEvents[i-2].Code || item["size"] != nil || item["sha256"] != nil || !slices.Equal(item["requests"].([]string), req) {
				t.Fatal("wrong failure metadata", item)
			}
		}
	}
	if len(turn.treeFiles) != 2 || string(turn.treeFiles[pcOutDir+"A/a.txt"].Data) != "first" || string(turn.treeFiles[pcOutDir+"B/d.txt"].Data) != "fourth" || len(turn.members) != 0 {
		t.Fatal("private members were lost or published")
	}
	rec := f.z.history.Events[len(f.z.history.Events)-1]
	if rec.Outcome == nil || rec.Outcome.Tree == nil || len(rec.Outcome.Members) != 5 || len(rec.Outcome.Tree.Lists) != 2 || rec.Request.PC != nil || !slices.Equal(rec.Request.TreeEvents, q.PC.TreeEvents) {
		t.Fatal("missing normalized observations")
	}
	f.restart()
	turn = f.z.turns[q.ID]
	if len(f.z.slots) != 0 || turn == nil || len(turn.treeFiles) != 2 || string(turn.treeFiles[pcOutDir+"B/d.txt"].Data) != "fourth" {
		t.Fatal("replay lost files or restarted the station")
	}
}

func TestPCTreeEventReplay(t *testing.T) {
	f := collectionStart(t, false)
	sent, paths := multiGetSource(f, "codex", []string{"a.txt", "b.txt", "c.txt", "d.txt"}, []string{"a", "b", "c", "d"})
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 32
	}
	q := treeObservation(sent, []pcTreeEvent{{2, "write"}, {3, "offline"}}, "get", "-r", path.Dir(paths[0]), "data/transfer/out")
	r := f.send(q, "pc-get")
	rows := r["files"].([]row)
	if r["exit_code"] != 3 || len(rows) != 3 || rows[0]["state"] != "done" || rows[1]["state"] != "failed" || rows[2]["state"] != "offline" || rows[2]["reason"] != "offline" || rows[2]["size"] != nil || rows[2]["sha256"] != nil || !slices.Equal(rows[2]["requests"].([]string), []string{"get"}) {
		t.Fatal(r)
	}
	n := len(f.z.history.Events) - 1
	original := f.z.history.Events[n]
	if original.Revision < 33 || original.Outcome == nil || len(original.Outcome.Members) != 3 || original.Outcome.Members[1].Text != "write" || original.Outcome.Members[2].Text != "offline" {
		t.Fatal("wrong persisted interruption")
	}
	// None of these edits would change the displayed rows. Recreate the
	// snapshot checksum on every attempt to exercise the receipt itself.
	for name, edit := range map[string]func(*pcTreeReceipt){
		"write failure size": func(v *pcTreeReceipt) { v.Lists[0][1].Size++ },
		"offline size":       func(v *pcTreeReceipt) { v.Lists[0][2].Size++ },
		"renamed tail":       func(v *pcTreeReceipt) { v.Lists[0][3].Path = "other.txt" },
		"missing tail":       func(v *pcTreeReceipt) { v.Lists[0] = v.Lists[0][:3] },
		"added tail": func(v *pcTreeReceipt) {
			v.Lists[0] = append(v.Lists[0], pcTreeEntry{Path: "extra.txt", Size: 2})
		},
	} {
		h := *f.z.history
		h.Events = slices.Clone(h.Events)
		rec := &h.Events[n]
		o := *original.Outcome
		tree := *o.Tree
		tree.Lists = [][]pcTreeEntry{slices.Clone(tree.Lists[0])}
		edit(&tree)
		o.Tree = &tree
		rec.Outcome = &o
		if rec.resultHash(r) == original.Result {
			t.Fatal("receipt omitted listing information", name)
		}
		if _, e := replayConnectionHistory(t, &h); e == nil {
			t.Fatal("accepted altered listing", name)
		}
	}
	for i, change := range []func(*zoneRecord){
		func(r *zoneRecord) { r.Revision = 32 },
		func(r *zoneRecord) { r.Request.TreeEvents = nil },
		func(r *zoneRecord) { r.Request.TreeEvents[0].Code = "failed" },
		func(r *zoneRecord) { r.Request.TreeEvents[0].Index = 1 },
		func(r *zoneRecord) { r.Request.TreeEvents[1].Index = 4 },
		func(r *zoneRecord) { r.Request.TreeEvents[1].Code = "write" },
		func(r *zoneRecord) { r.Outcome.Members[1].File = r.Outcome.Members[0].File },
		func(r *zoneRecord) { r.Outcome.Members[1].Text = "failed" },
		func(r *zoneRecord) { r.Outcome.Members[2].State = "failed" },
		func(r *zoneRecord) { r.Outcome.Members = append(r.Outcome.Members, r.Outcome.Members[0]) },
	} {
		h := *f.z.history
		h.Events = slices.Clone(h.Events)
		rec := &h.Events[n]
		rec.Request.TreeEvents = slices.Clone(original.Request.TreeEvents)
		o := *original.Outcome
		o.Members = slices.Clone(o.Members)
		rec.Outcome = &o
		change(rec)
		if _, e := replayConnectionHistory(t, &h); e == nil {
			t.Fatal("accepted altered history", i)
		}
	}
	f.restart()
	if got := f.z.turns[q.ID]; got == nil || got.output == nil || got.output.Name != "a.txt" || treeEventOutput(f, got, "a.txt") != "a" || !slices.Equal(got.zipSources, paths[:1]) {
		t.Fatal("replay did not retain precisely the completed prefix")
	}
}

func TestPCTreeEventResultDigest(t *testing.T) {
	f := collectionStart(t, false)
	sent, paths := multiGetSource(f, "codex", []string{"A/a.txt", "B/b.txt"}, []string{"alpha", "beta"})
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 32
	}
	a, b := path.Dir(paths[0]), path.Dir(paths[1])
	r := f.send(pcObservation(sent, "get", "-r", a, pcOutDir), "pc-get")
	h := f.z.history
	rec := &h.Events[len(h.Events)-1]
	if rec.Result == rowHash(r) || rec.Result != rec.resultHash(r) {
		t.Fatal("new directory receipt did not bind its listing")
	}
	rec.Result = rowHash(r)
	if _, e := replayConnectionHistory(t, h); e == nil {
		t.Fatal("new history accepted a legacy result digest")
	}
	// A genuine v32 directory receipt has only the old listing fields.
	rec.Revision = 32
	rec.Outcome.Tree = &pcTreeReceipt{Job: rec.Outcome.Tree.Job, Lists: rec.Outcome.Tree.Lists}
	if _, e := replayConnectionHistory(t, h); e != nil {
		t.Fatal("old directory history rejected", e)
	}
	r = f.send(treeObservation(sent, []pcTreeEvent{{1, "offline"}}, "get", "-rf", a, b, pcOutDir), "pc-get")
	rec = &h.Events[len(h.Events)-1]
	if r["exit_code"] != 3 || len(rec.Outcome.Tree.Lists) != 1 {
		t.Fatal("wrong interruption", r)
	}
	if _, e := replayConnectionHistory(t, h); e != nil {
		t.Fatal("mixed directory history rejected", e)
	}
	rec.Request.Params[1] = path.Dir(b) + "/other"
	if rec.resultHash(r) == rec.Result {
		t.Fatal("receipt omitted the unvisited source")
	}
	if _, e := replayConnectionHistory(t, h); e == nil {
		t.Fatal("accepted an altered source after interruption")
	}
}

func TestPCTreeEventResume(t *testing.T) {
	var buf bytes.Buffer
	archive := zip.NewWriter(&buf)
	names := []string{"a.txt", "b.txt", "c.txt", "d.txt", "e.txt"}
	for _, name := range names {
		w, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte("data-" + name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	p := newTestSupervisor(t, false)
	step := func(q zoneInput, action string) row {
		t.Helper()
		return supervisedStep(t, p, q, action)
	}
	step(inboundMsg("file", "batch.zip", buf.String(), 0), "buffer")
	step(dispatchMsg("cap", "@codex 解包"), "buffer")
	flush := step(zoneInput{Op: "advance", Seconds: 4}, "flushed")
	id := flush["items"].([]any)[0].(map[string]any)["id"].(string)
	sent := step(assistCommand(id, ""), "assistant")
	job := step(pcObservation(sent, "run", "ZIP解包", nativeInput+"batch.zip", "--bg"), "submitted")["job"].(string)
	step(pcObservation(sent, "wait", job), "completed")
	args := []string{"get", "-r", "成果/unpacked-" + job, "data/transfer/out"}
	check := func(events []pcTreeEvent, code int, states ...string) {
		t.Helper()
		r := step(treeObservation(sent, events, args...), "pc-get")
		files := r["files"].([]any)
		if r["job"] != job || r["exit_code"] != float64(code) || len(files) != len(states) {
			t.Fatal(r)
		}
		for i, state := range states {
			file := files[i].(map[string]any)
			if file["state"] != state || file["name"] != names[i] {
				t.Fatal(file)
			}
			if state == "done" || state == "kept" {
				if file["sha256"] != digestFile([]byte("data-"+names[i])) {
					t.Fatal("wrong retained data", file)
				}
				req := file["requests"].([]any)
				if state == "done" && (len(req) != 1 || req[0] != "get") || state == "kept" && len(req) != 0 {
					t.Fatal("downloaded a retained member or missed a transfer", file)
				}
			}
		}
	}
	check([]pcTreeEvent{{2, "write"}, {4, "offline"}}, 3, "done", "failed", "done", "offline")
	step(zoneInput{Op: "restart-workspace"}, "restarted")
	check([]pcTreeEvent{{4, "failed"}}, 1, "kept", "done", "kept", "failed", "done")
	step(zoneInput{Op: "restart-workspace"}, "restarted")
	check(nil, 0, "kept", "kept", "kept", "done", "kept")
	step(zoneInput{Op: "restart-workspace"}, "restarted")
	check(nil, 0, "kept", "kept", "kept", "kept", "kept")
}

func TestPCTreeEventForcedReplacement(t *testing.T) {
	f := collectionStart(t, false)
	sent, paths := multiGetSource(f, "codex", []string{"draft/a.txt", "final/a.txt", "final/b.txt"}, []string{"draft", "final", "extra"})
	dest := strings.TrimSuffix(pcOutDir, "/")
	f.send(pcObservation(sent, "get", "-r", path.Dir(paths[0]), dest), "pc-get")
	q := treeObservation(sent, []pcTreeEvent{{1, "write"}}, "get", "-rf", path.Dir(paths[1]), dest)
	got := f.send(q, "pc-get")
	rows := got["files"].([]row)
	turn := f.z.turns[q.ID]
	if got["exit_code"] != 1 || len(rows) != 2 || rows[0]["state"] != "failed" || rows[1]["state"] != "done" ||
		!slices.Equal(turn.zipSources, []string{paths[0], paths[2]}) || turn.output == nil || treeEventOutput(f, turn, "a.txt") != "draft" {
		t.Fatal("failed overwrite lost an earlier file", got)
	}
	f.restart()
	turn = f.z.turns[q.ID]
	if !slices.Equal(turn.zipSources, []string{paths[0], paths[2]}) || turn.output == nil || treeEventOutput(f, turn, "a.txt") != "draft" {
		t.Fatal("replay replaced an earlier file after a failed overwrite")
	}
}
