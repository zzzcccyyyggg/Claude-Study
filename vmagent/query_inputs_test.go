package vmagent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"wscompute/station"
)

func TestQueryInputProbe(t *testing.T) {
	testQueryInputProbe(t, newTestFolder(t, -1))
}

func TestLoadTableStopsWhenCanceled(t *testing.T) {
	f := newTestFolder(t, -1)
	const name = "素材/取消.csv"
	if err := f.desktop.WriteFile(name, []byte("id\n1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.loadTable(ctx, name); !errors.Is(err, context.Canceled) {
		t.Fatalf("loadTable error = %v, want context.Canceled", err)
	}
}

func testQueryInputProbe(t *testing.T, f *FolderService) {
	t.Helper()
	ctx := t.Context()
	const src = "素材/输入.csv"
	const unused = "素材/未用.json"
	const sql = "SELECT * FROM 表1"
	for name, text := range map[string]string{src: "id\n1\n", unused: `{"id":2}`, "素材/空.csv": ""} {
		if err := f.desktop.WriteFile(name, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.desktop.Mkdir("素材/目录.csv", 0700); err != nil {
		t.Fatal(err)
	}
	const big = "素材/边界.csv"
	resize := func(n int64) {
		t.Helper()
		file, err := f.desktop.OpenFile(big, os.O_WRONLY|os.O_CREATE, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if err = file.Truncate(n); err != nil {
			file.Close()
			t.Fatal(err)
		}
		if err = file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	// The preflight checks file attributes, not SQL or data in unused files.
	resize(32 << 20)
	if err := f.probeQueryInputs(ctx, []string{src, big, src}); err != nil {
		t.Fatal(err)
	}
	resize(32<<20 + 1)
	reject := func(want error, args ...string) {
		t.Helper()
		q := station.TaskRequest{Task: "表格查询", Args: args}
		r, err := f.perform(ctx, "refused", q)
		defer r.Finish(false)
		if err == nil || want != nil && !errors.Is(err, want) || r.Output != nil || r.Query != nil {
			t.Fatalf("args=%v got %v, expected %v", args, err, want)
		}
		if _, err := f.desktop.Stat("成果/query-refused.csv"); !os.IsNotExist(err) {
			t.Fatal("unexpected file", err)
		}
	}
	reject(os.ErrNotExist, src, "素材/缺失.csv", sql)
	reject(os.ErrNotExist, "素材/缺失.csv", src, "SELECT * FROM 表2")
	reject(os.ErrNotExist, src, unused, src, unused, src, unused, src, "素材/缺失.csv", sql)
	reject(errTooLarge, src, big, sql)
	reject(errTooLarge, src, big, "素材/缺失.csv", sql)
	reject(nil, src, "素材/目录.csv", sql)
	reject(nil, src, "素材/空.csv", sql)
	reject(errQuery, src, "素材/缺失.csv", "素材/不接受.txt", sql)
	reject(errQuery, src, "素材/缺失.csv", "SELECT * FROM 表; SELECT * FROM 表")
	reject(errQuery, src, "素材/未用.json", "SELECT * FROM 表3")
	reject(errQuery, src, "素材/../错误.json", sql)
	f.running["test"] = &folderTransfer{path: unused}
	defer delete(f.running, "test")
	reject(errFolderBusy, src, unused, sql)
	delete(f.running, "test")
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := f.query(stop, "cancel", []string{src, "素材/缺失.csv", sql}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestQueryInputJoin(t *testing.T) {
	testQueryInputJoin(t, newTestFolder(t, -1))
}

func testQueryInputJoin(t *testing.T, f *FolderService) {
	t.Helper()
	const l, r = "素材/左.csv", "素材/右.csv"
	const x, y = "素材/宽1.csv", "素材/宽2.csv"
	wide := func(prefix string) string {
		var b strings.Builder
		b.WriteString("id")
		for i := 0; i < 63; i++ {
			fmt.Fprintf(&b, ",%s%d", prefix, i)
		}
		return b.String() + "\n1" + strings.Repeat(",2", 63) + "\n"
	}
	for name, contents := range map[string]string{
		l: "id,备注,Code,金额\n1,a,aa,2\n1,b,bb,3\n",
		r: "id,备注,code,地区\n1,x,xx,北\n",
		x: wide("l"), y: wide("r"),
	} {
		if err := f.desktop.WriteFile(name, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(id, want string, args ...string) {
		t.Helper()
		q := station.TaskRequest{Task: "表格查询", Args: args}
		v, err := f.perform(t.Context(), id, q)
		defer v.Finish(false)
		if want == "" {
			if !errors.Is(err, errQuery) || v.Output != nil || v.Query != nil {
				t.Fatal(args, err)
			}
			return
		}
		if err != nil || v.Query == nil || v.Output == nil || v.Query.Rows != 1 || len(v.Query.Preview) != 1 {
			t.Fatal(args, err)
		}
		if err = v.Finish(true); err != nil {
			t.Fatal(err)
		}
		data, err := f.desktop.ReadFile(v.Output.Path)
		if err != nil || string(data) != want {
			t.Fatalf("%s got %q want %q (%v)", id, data, want, err)
		}
	}
	const pair = " FROM 表1 JOIN 表2 USING(id)"
	check("count", "件数\n2\n", l, r, "SELECT count(*) AS 件数"+pair)
	check("group", "地区,金额总计\n北,5\n", l, r, "SELECT 地区, sum(金额) AS 金额总计"+pair+" GROUP BY 地区")
	check("key", "id,件数\n1,2\n", l, r, "SELECT id, count(*) AS 件数"+pair+" GROUP BY 1")
	check("same", "总计\n4\n", l, l, "SELECT count(*) AS 总计"+pair)
	check("positions", "总计\n4\n", l, r, r, r, r, r, r, l, "SELECT count(*) AS 总计 FROM 表8 JOIN 表1 USING(id)")
	check("wide", "l62,r62\n2,2\n", x, y, "SELECT l62,r62"+pair)
	for _, sql := range []string{
		"SELECT 备注" + pair, "SELECT code" + pair, "SELECT count(Code)" + pair,
		"SELECT count(*)" + pair + " GROUP BY 备注", "SELECT *" + pair,
		"SELECT 金额 AS 列,地区 AS 列" + pair,
	} {
		check("ambiguous", "", l, r, sql)
	}
	check("wideStar", "", x, y, "SELECT *"+pair)
}
