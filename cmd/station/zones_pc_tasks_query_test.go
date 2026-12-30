package main

import (
	"slices"
	"strings"
	"testing"

	"wscompute/station"
)

func TestPCTableQueryOrder(t *testing.T) {
	files := []labFile{{Name: "订单.parquet"}, {Name: "地区.json"}, {Name: "对照.csv"}}
	const a, b, c = nativeInput + "订单.parquet", nativeInput + "地区.json", nativeInput + "对照.csv"
	const sql = "SELECT * FROM 表1 JOIN 表2 USING (地区)"
	for _, tc := range []struct {
		sources []string
		unique  []string
	}{
		{[]string{a, b, c}, []string{a, b, c}},
		{[]string{b, a}, []string{b, a}},
		{[]string{c}, []string{c}},
		{[]string{b, a, b, c, a, a, b, c}, []string{b, a, c}},
	} {
		argv := append([]string{"pc", "--站", "2", "run", "--bg", "表格查询"}, tc.sources...)
		argv = append(argv, "--bg", "--", sql)
		cmd, e := parsePCCommand(argv, files)
		if e != nil || cmd.Op != "compute" || cmd.Slot != 2 || !cmd.Background {
			t.Fatal(cmd, e)
		}
		if len(tc.sources) == len(files) && !slices.Equal(cmd.Params, []string{sql}) {
			t.Fatal("changed existing ordered event", cmd)
		}
		argv[len(argv)-1] = "changed"
		q, paths, selected, e := zoneTask(cmd.Task, batchDir(1), files, cmd.Params)
		if e != nil || len(selected) != len(tc.unique) || len(paths) != len(tc.unique) || len(q.Args) != len(tc.sources)+1 || q.Args[len(tc.sources)] != sql {
			t.Fatal(q, paths, selected, e)
		}
		for i, p := range tc.unique {
			if nativeInput+selected[i].Name != p || paths[i] != batchDir(1)+selected[i].Name {
				t.Fatal("transfer order", paths)
			}
		}
		for i, p := range tc.sources {
			if q.Args[i] != batchDir(1)+strings.TrimPrefix(p, nativeInput) {
				t.Fatal("table position", q.Args)
			}
		}
	}
}

func TestPCTableQueryBoundaries(t *testing.T) {
	const one = nativeInput + "表.csv"
	files := []labFile{{Name: "表.csv"}}
	prefix := []string{"pc", "run", "表格查询"}
	for _, args := range [][]string{
		{}, {one}, {one, ""}, {one, "--bg"}, {one, one}, {one, nativeInput + "未授权.json", "SELECT * FROM 表"},
		{"素材/表.csv", one, "SELECT * FROM 表"}, {one, "素材/表.csv", "SELECT * FROM 表"},
		{one, one, one, one, one, one, one, one, one, "SELECT * FROM 表"},
		{one, "-- SQL\nSELECT 1"}, {"../表.csv", "SELECT 1"}, {"素材/CON.csv", "SELECT 1"},
		{"素材/a.csv", "素材/b.txt", "SELECT 1"}, {"素材/表.csv", strings.Repeat("x", 8193)},
	} {
		if _, e := parsePCInputs(append(slices.Clone(prefix), args...), files, true); e == nil {
			t.Fatalf("accepted %q", args)
		}
	}
	for _, bad := range [][]labFile{nil, {{Name: "表.csv"}, {Name: "表.CSV"}}, {{Name: "表.csv"}, {Name: "b.csv"}, {Name: "c.csv"}, {Name: "d.csv"}, {Name: "e.csv"}, {Name: "f.csv"}}} {
		if _, e := parsePCInputs(append(slices.Clone(prefix), one, "select 1"), bad, true); e == nil {
			t.Fatal(bad)
		}
	}
	if _, _, _, e := zoneTask("表格查询", batchDir(1), files, []string{"素材/其他.csv", "select 1"}); e == nil {
		t.Fatal("raw compute used a path outside this turn")
	}
}

func TestPCTableQueryStaged(t *testing.T) {
	const a, b, c = "素材/甲/清单.csv", "素材/乙/清单.csv", "同名.json"
	const sql = "SELECT * FROM 表1 JOIN 表2 USING (item)"
	stage := &pcStage{request: "a", prefix: batchDir(9), entries: map[string]pcStagedFile{a: {}, b: {}, c: {}}}
	s := &localSlot{stages: []*pcStage{stage}}
	cmd, e := parsePCInputs([]string{"pc", "run", "表格查询", b, a, b, c, sql}, []labFile{{Name: "清单.csv"}}, true)
	if e != nil || cmd.Op != "pc-run" {
		t.Fatal(cmd, e)
	}
	n, e := s.pcPlan("a", cmd.Task, cmd.Params)
	if e != nil || n != 4 {
		t.Fatal(n, e)
	}
	q, paths, e := stage.task(cmd.Task, cmd.Params[:n], cmd.Params[n:])
	if e != nil || !slices.Equal(paths, []string{stage.prefix + b, stage.prefix + a, stage.prefix + b, stage.prefix + c}) ||
		!slices.Equal(q.Args, append(slices.Clone(paths), sql)) {
		t.Fatal(q, paths, e)
	}
	if _, e = s.pcPlan("b", cmd.Task, cmd.Params); e == nil {
		t.Fatal("borrowed another turn's stage")
	}
	delete(stage.entries, a)
	if _, e = s.pcPlan("a", cmd.Task, cmd.Params); e == nil {
		t.Fatal("deleted table still available")
	}
	stage.job = "done"
	if _, _, e = stage.task(cmd.Task, []string{b}, []string{sql}); e == nil {
		t.Fatal("reused consumed stage")
	}
}

func TestPCTableQuerySubsetReplay(t *testing.T) {
	f := collectionStart(t, false)
	f.send(inboundMsg("one", "未选.csv", "x\n1\n", 0), "buffer")
	large := "x\n" + strings.Repeat("1\n", station.InlineBytes/2)
	f.send(inboundMsg("two", "选中.csv", large, 0), "buffer")
	f.send(dispatchMsg("caption", "@codex 核对第二份表格"), "buffer")
	f.inFlush(4)
	sent := tickSent(f)
	const selected = nativeInput + "选中.csv"
	const sql = "SELECT * FROM 表"
	cmd, err := f.z.assistantPC(pcObservation(sent, "run", "表格查询", selected, sql, "--bg"))
	if err != nil || cmd.Mode != "background" || !slices.Equal(cmd.Params, []string{selected, sql}) {
		t.Fatal(cmd, err)
	}
	// Stop at the first transferred block. Never run the query in this test.
	cmd.Mode = "interrupt-upload"
	r := f.send(cmd, "interrupted")
	uploadProgress(t, r, 1, 0, 1, int64(len(large)))
	if !slices.Equal(r["requests"].([]string), []string{"put", "xfer.pc", "chunk"}) {
		t.Fatal(r)
	}
	f.restart()
	pending := f.z.turns[cmd.ID].upload
	if pending == nil || pending.receipt.File != 1 || !slices.Equal(pending.params, cmd.Params) || len(f.z.slots) != 0 {
		t.Fatal(pending)
	}
	other := cmd
	other.Params = []string{nativeInput + "未选.csv", sql}
	f.reject(other)
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(cmd)
}
