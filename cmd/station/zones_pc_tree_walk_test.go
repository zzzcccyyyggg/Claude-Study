package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"wscompute/station"
)

func TestPCTreeArguments(t *testing.T) {
	const root = "成果/unpacked-job-01"
	out := strings.TrimSuffix(pcOutDir, "/")
	for _, tc := range []struct {
		args, params []string
		force, yes   bool
	}{
		{[]string{"-r", "/" + root + "/甲/"}, []string{root + "/甲", ""}, false, false},
		{[]string{"-fr", root, "./"}, []string{root, ""}, true, false},
		{[]string{"--recursive", "./" + root, "--yes", "./收件/"}, []string{root, "收件/"}, false, true},
		{[]string{root, "-rfy", out}, []string{root, out}, true, true},
		{[]string{"--recursive", "--force", root + "/甲", root + "/乙/", "--yes", "--", pcOutDir}, []string{root + "/甲", root + "/乙", pcOutDir}, true, true},
		{[]string{"-yr", "--", root, "-存档"}, []string{root, "-存档"}, false, true},
	} {
		c, err := parsePCCommand(append([]string{"pc", "--站", "2", "get"}, tc.args...), nil)
		if err != nil || c.Op != "pc-get" || c.Slot != 2 || !c.Recursive || c.Force != tc.force || c.Yes != tc.yes ||
			c.Many || c.JSON || !slices.Equal(c.Params, tc.params) {
			t.Errorf("%q: %#v %v", tc.args, c, err)
		}
	}
	c, err := parsePCCommand([]string{"pc", "get", root + "/子/报告.txt", out}, nil)
	if err != nil || !c.ExplicitOut || c.Recursive || !slices.Equal(c.Params, []string{root + "/子/报告.txt", "报告.txt"}) {
		t.Fatal(c, err)
	}
	for _, bad := range [][]string{
		{"-r"}, {"-r", root, ""}, {"-R", root}, {"-rx", root}, {"--json", "-r", root},
		{"-r", "素材/甲"}, {"-r", "成果/unpacked-"}, {"-r", root + "/../b"}, {"-r", root + "/.hidden"},
		{"-r", root + "/a", "成果/unpacked-job-02/b", pcOutDir}, {"-r", root + "/a", root + "/B/A", pcOutDir},
		{"-r", root + "/a", root + "/b", "./"},
	} {
		if c, e := parsePCCommand(append([]string{"pc", "get"}, bad...), nil); e == nil {
			t.Errorf("accepted %q as %#v", bad, c)
		}
	}
}

func TestPCTreePathsAndEvents(t *testing.T) {
	const root = "成果/unpacked-job"
	out := strings.TrimSuffix(pcOutDir, "/")
	for _, s := range []string{"汇总.txt", "收件/甲/目录 2/汇总.txt", pcOutDir + "报告.txt", pcOutDir + "乙/统计.csv"} {
		if !validPCTreePath(s) {
			t.Errorf("rejected %q", s)
		}
	}
	for _, s := range []string{"", ".", "..", "/tmp/a.txt", "C:/临时", "~/a", "a\\b", "a/../b", "a//b", "a/./b", "data", "data/transfer/in/x", "DATA/transfer/out/甲", "data/transfer/outside/file", "目录/.git", "资料/CON", "资料/密钥.pem", "a/\u202eb", "a/%2e%2e", "a/尾 ", "a/" + strings.Repeat("段/", 32) + "x"} {
		if validPCTreePath(s) {
			t.Errorf("accepted file %q", s)
		}
		if _, e := parsePCCommand([]string{"pc", "get", "-r", root, s}, nil); e == nil {
			t.Errorf("accepted directory %q", s)
		}
	}
	for _, s := range []string{out, pcOutDir, "目录/", "./收件/新.txt"} {
		if validPCTreePath(s) {
			t.Errorf("not a canonical file %q", s)
		}
	}
	q := zoneInput{Op: "pc-get", ID: "item-one", Slot: 2, Mode: "tree", Params: []string{root, out}}
	for _, mode := range []string{"tree", "tree-yes", "tree-f", "tree-f-yes"} {
		q.Mode = mode
		if !validPCTreeRequest(q) {
			t.Fatal(q)
		}
	}
	for _, change := range []func(*zoneInput){
		func(q *zoneInput) { q.ID = "" }, func(q *zoneInput) { q.Op = "pc-ls" }, func(q *zoneInput) { q.Slot = 4 },
		func(q *zoneInput) { q.Task = "ZIP解包" }, func(q *zoneInput) { q.Mode = "tree-yes-f" },
		func(q *zoneInput) { q.Params = []string{root} }, func(q *zoneInput) { q.Params = []string{root + "/", out} },
		func(q *zoneInput) { q.Params = []string{root, "./收件"} },
	} {
		bad := q
		change(&bad)
		if validPCTreeRequest(bad) {
			t.Fatalf("accepted invalid event %+v", bad)
		}
	}
}

func TestPCTreeBreadthFirst(t *testing.T) {
	const root = "成果/unpacked-job"
	pages := map[string][]station.Entry{
		root:            {{Name: "B", Dir: true}, {Name: "A", Dir: true}, {Name: "first.txt", Size: 1}, {Name: "empty", Dir: true}, {Name: "zero.txt"}},
		root + "/B":     {{Name: "sub", Dir: true}, {Name: "same.txt", Size: 2}, {Name: "special", Other: true, Size: 5}},
		root + "/A":     {{Name: "same.txt", Size: 3}},
		root + "/empty": {},
		root + "/B/sub": {{Name: "last.txt", Size: 4}},
	}
	var calls []string
	list := func(dir string) (*station.LsReply, error) {
		calls = append(calls, dir)
		return &station.LsReply{Path: dir, Dir: true, Entries: pages[dir]}, nil
	}
	got, err := walkPCPages(t.Context(), root, list)
	want := []pcTreeEntry{{"first.txt", 1}, {"zero.txt", -1}, {"B/same.txt", 2}, {"B/special", -1}, {"A/same.txt", 3}, {"B/sub/last.txt", 4}}
	if err != nil || !slices.Equal(want, got) || !slices.Equal(calls, []string{root, root + "/B", root + "/A", root + "/empty", root + "/B/sub"}) {
		t.Fatal(got, calls, err)
	}
	if v, e := walkPCPages(t.Context(), root+"/empty", list); e != nil || v == nil || len(v) != 0 {
		t.Fatal(v, e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	before := len(calls)
	if v, e := walkPCPages(ctx, root, list); e == nil || v != nil || len(calls) != before {
		t.Fatal(v, e, calls)
	}
}

func TestPCTreeInvalidPages(t *testing.T) {
	const root = "成果/unpacked-job"
	const child = root + "/child"
	for _, bad := range []*station.LsReply{
		nil, {Path: child, Dir: true}, {Path: child, Entries: []station.Entry{}},
		{Path: child, Dir: true, Truncated: true, Entries: []station.Entry{}},
		{Path: root, Dir: true, Entries: []station.Entry{}},
		{Path: child, Dir: true, Entries: []station.Entry{{Name: "../x"}}},
		{Path: child, Dir: true, Entries: []station.Entry{{Name: "a/b"}}},
		{Path: child, Dir: true, Entries: []station.Entry{{Name: "file.txt", Size: -2}}},
		{Path: child, Dir: true, Entries: []station.Entry{{Name: "A", Dir: true}, {Name: "a"}}},
		{Path: child, Dir: true, Entries: []station.Entry{{Name: "ß.txt"}, {Name: "SS.txt"}}},
		{Path: child, Dir: true, Entries: []station.Entry{{Name: "文件.pem", Other: true}}},
	} {
		v, e := walkPCPages(t.Context(), root, func(dir string) (*station.LsReply, error) {
			if dir != root {
				return bad, nil
			}
			return &station.LsReply{Path: dir, Dir: true, Entries: []station.Entry{{Name: "first.txt", Size: 1}, {Name: "child", Dir: true}}}, nil
		})
		if e == nil || v != nil {
			t.Fatalf("returned partial result %v %v for %#v", v, e, bad)
		}
	}
}

func TestPCTreeWalkLimits(t *testing.T) {
	const root = "成果/unpacked-job"
	entries := func(count int, dirs bool) []station.Entry {
		slice := make([]station.Entry, count)
		for i := range slice {
			slice[i] = station.Entry{Name: fmt.Sprintf("n%d", i), Dir: dirs}
		}
		return slice
	}
	for _, count := range []int{maxPCMembers, maxPCMembers + 1, station.ListLimit + 1} {
		v, e := walkPCPages(t.Context(), root, func(dir string) (*station.LsReply, error) {
			return &station.LsReply{Path: dir, Dir: true, Entries: entries(count, false)}, nil
		})
		if count == maxPCMembers {
			if e != nil || len(v) != count || v[count-1].Size != -1 {
				t.Fatal(v, e)
			}
		} else if e == nil || v != nil {
			t.Fatal(count, v, e)
		}
	}
	calls := 0
	v, e := walkPCPages(t.Context(), root, func(dir string) (*station.LsReply, error) {
		calls++
		n := min(station.ListLimit, maxPCTreeDirs/2)
		return &station.LsReply{Path: dir, Dir: true, Entries: entries(n, true)}, nil
	})
	if e == nil || v != nil || calls != 2 {
		t.Fatal(v, e, calls)
	}
}

func TestPCTreeRelayAndSelection(t *testing.T) {
	f := collectionStart(t, false)
	sent, _ := multiGetSource(f, "codex", []string{"z.txt", "A/报告.txt", "B/报告.txt", "A/more/detail.txt", "empty/", "zero.txt"}, []string{"top", "first", "second", "abc", "", ""})
	turn := f.z.turns[sent["id"].(string)]
	root := "成果/unpacked-" + turn.stationJobID
	s := f.z.slots[turn.stationSlot]
	q, err := f.z.assistantPC(pcObservation(sent, "get", "-rfy", root, pcOutDir))
	if err != nil || !validPCTreeRequest(q) || q.Mode != "tree-f-yes" {
		t.Fatal(q, err)
	}
	if _, _, err := f.z.pcFolderOwner(q); err != nil {
		t.Fatal(err)
	}
	turn.deferred = &station.OutputFile{Path: root}
	if _, err := f.z.assistantPC(pcObservation(sent, "get", "-r", root, pcOutDir)); err == nil {
		t.Fatal("accepted deferred output as tree")
	}
	turn.deferred = nil
	turn.treeDetached = true
	if _, _, err := f.z.pcFolderOwner(q); err == nil {
		t.Fatal("detached station still available")
	}
	turn.treeDetached = false
	ctx := t.Context()
	key := stationAddress{Comm: "ws01", Work: "ws02", Slot: turn.stationSlot, Allocation: 1}
	w := &deferredWorkerWire{ctx: ctx, p: &zoneSupervisor{stations: map[stationAddress]*ownedStation{key: {slot: s}}}}
	pipe := &workspacePipe{in: bufio.NewScanner(&w.replies), out: json.NewEncoder(w)}
	proxy := &localSlot{proxy: &slotProxy{pipe: pipe, address: key}}
	want := []pcTreeEntry{{"z.txt", 3}, {"zero.txt", -1}, {"A/报告.txt", 5}, {"B/报告.txt", 6}, {"A/more/detail.txt", 3}}
	for _, slot := range []*localSlot{s, proxy} {
		if v, e := slot.walkPCTree(ctx, turn, root); e != nil || !slices.Equal(v, want) {
			t.Fatal(v, e)
		}
	}
	var calls []string
	for _, c := range w.calls {
		if c.Address != key || c.Op != "folder" || c.Folder == nil || c.Folder.Op != "pc-tree-ls" ||
			c.Folder.Job != turn.stationJobID || c.Folder.Request != turn.id {
			t.Fatalf("wrong relay: %+v", c)
		}
		calls = append(calls, c.Folder.Path)
	}
	if !slices.Equal(calls, []string{root, root + "/A", root + "/B", root + "/empty", root + "/A/more"}) {
		t.Fatal(calls)
	}
	if v, e := s.walkPCTree(ctx, turn, root+"/z.txt"); e == nil || v != nil {
		t.Fatal(v, e)
	}
	seq := s.seq
	for _, bad := range []pcFolderRequest{
		{"pc-tree-ls", turn.stationJobID, "other-turn", root},
		{"pc-tree-ls", "other-job", turn.id, root},
		{"pc-tree-ls", turn.stationJobID, turn.id, "成果/unpacked-other-job"},
		{"pc-tree-ls", turn.stationJobID, turn.id, "素材"},
	} {
		if v, e := s.readPCFolder(ctx, bad); e == nil || v != nil || s.seq != seq {
			t.Fatalf("%+v reached station", bad)
		}
	}
}
