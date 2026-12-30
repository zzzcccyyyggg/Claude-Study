package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPanelTableExample(t *testing.T) {
	sample := zoneInput{Op: "compute", ID: "request", Task: "表格查询", Mode: "background", Params: []string{panelJoin}}
	if !browserEvent(sample) {
		t.Fatal("missing built-in join")
	}
	for _, edit := range []func(*zoneInput){
		func(q *zoneInput) { q.ID = "" },
		func(q *zoneInput) { q.Mode = "" },
		func(q *zoneInput) { q.Op = "act" },
		func(q *zoneInput) { q.Slot = 2 },
		func(q *zoneInput) { q.Task = "文件校验" },
		func(q *zoneInput) { q.Params = nil },
		func(q *zoneInput) { q.Params = []string{"SELECT * FROM 表"} },
		func(q *zoneInput) { q.Params = []string{panelJoin, "extra"} },
		func(q *zoneInput) { q.Params = []string{"订单.csv", panelJoin} },
	} {
		q := sample
		edit(&q)
		if browserEvent(q) {
			t.Fatal("expected to reject", q)
		}
	}
}

func TestTableToolLaunch(t *testing.T) {
	if got, err := storedToolset(nil); err != nil || got != (stationToolset{}) {
		t.Fatal(got, err)
	}
	dir := t.TempDir()
	other := filepath.Join(dir, "unverified")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "duckdb.exe"), []byte("not the pinned database"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-table-tools"}, {"-table-tools", ""}, {"-table-tools", "."},
		{"-table-tools", dir}, {"-table-tools", other}, {"-tools", dir}, {"-table-tools", dir, dir},
	} {
		if got, err := storedToolset(args); err == nil || got != (stationToolset{}) {
			t.Fatal("unexpected tool selection", args)
		}
	}
}
