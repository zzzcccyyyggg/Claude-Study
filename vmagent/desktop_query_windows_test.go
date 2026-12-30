//go:build windows && amd64 && stationtools

package vmagent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"wscompute/station"
)

func TestWindowsQueryTools(t *testing.T) {
	f := newTestFolder(t, 64<<20)
	if err := f.UseWindowsTableTool(os.Getenv("WSCOMPUTE_TABLE_TOOLS")); err != nil {
		t.Fatal(err)
	}
	put := func(path string, data []byte) {
		t.Helper()
		if e := f.desktop.WriteFile(path, data, 0600); e != nil {
			t.Fatal(e)
		}
	}
	ctx := t.Context()
	a, b, c := "素材/金额.parquet", "素材/名称.csv", "项目/折扣.jsonl"
	w, err := f.workspace()
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	if e := w.root.WriteFile("empty.sql", nil, 0600); e != nil {
		t.Fatal(e)
	}
	// Generate a small local columnar input from fixed literals, without
	// reading external tables or relying on a checked-in binary fixture.
	if _, e := w.duck(ctx, duckLimits+"'a.parquet'"+duckLock+`COPY (SELECT * FROM (VALUES (1,9007199254740993::BIGINT),(1,2),(2,NULL)) t(id,amount)) TO 'a.parquet' (FORMAT PARQUET);
`); e != nil {
		t.Fatal(e)
	}
	pq, err := w.root.ReadFile("a.parquet")
	if err != nil {
		t.Fatal(err)
	}
	put(a, pq)
	put(b, []byte("id,地区\n1,西区\n"))
	put(c, []byte("{\"id\":1,\"rate\":0.5}\n{\"id\":2,\"rate\":0.125}\n"))
	run := func(id, want string, args ...string) *station.CSVQuery {
		t.Helper()
		q := station.TaskRequest{Task: "表格查询", Args: args}
		if e := q.Validate(); e != nil {
			t.Fatal(e)
		}
		got, e := f.perform(ctx, id, q)
		if e != nil {
			t.Fatal(id, e)
		}
		defer got.Finish(false)
		if got.Query == nil || got.Output == nil {
			t.Fatal(got)
		}
		if _, e = f.desktop.Stat(got.Output.Path); !os.IsNotExist(e) {
			t.Fatal("visible before commit")
		}
		if e = got.Finish(true); e != nil {
			t.Fatal(e)
		}
		buf, e := f.desktop.ReadFile(got.Output.Path)
		if e != nil || string(buf) != want || got.Output.Bytes != int64(len(buf)) {
			t.Fatalf("%s: got %q, expected %q (%v)", id, buf, want, e)
		}
		return got.Query
	}
	p := run("join", "地区,合计\n西区,9007199254740995\n", a, b, "SELECT 地区, sum(amount) AS 合计 FROM 表1 JOIN 表2 USING(id) GROUP BY 1 LIMIT 1")
	if p.Rows != 1 || *p.Preview[0][1] != "9007199254740995" {
		t.Fatal(p)
	}
	run("json", "记录,均值\n3,0.375\n", a, c, "SELECT count(*) AS 记录, avg(rate) AS 均值 FROM 表1 JOIN 表2 USING(id)")
	p = run("plain", "id,amount\n1,9007199254740993\n1,2\n2,\n", a, "SELECT * FROM 表")
	if p.Rows != 3 || p.Preview[2][1] != nil {
		t.Fatal(p)
	}
	run("empty", "id,amount\n", a, "SELECT * FROM 表 LIMIT 0")
	run("both", "地区,rate\n西区,0.5\n", b, c, "SELECT 地区, rate FROM 表1 JOIN 表2 USING(id)")
	put("素材/统计.csv", []byte("大数,日期,标志,小数,名称,空列\n9007199254740993,2024-12-12,true,1.5,二,\n9007199254740995,2024-12-13,false,3.5,一,\n,2024-12-14,,5.5,一,\n"))
	stats, err := f.perform(ctx, "stats", station.TaskRequest{Task: "表格统计", Args: []string{"素材/统计.csv"}})
	if err != nil || stats.Stats == nil || stats.Stats.Rows != 3 || len(stats.Stats.Columns) != 6 {
		t.Fatal(err, stats.Stats)
	}
	for i, want := range []struct {
		name, typ string
		distinct  int64
		cells     [4]string
	}{
		{"大数", "BIGINT", 2, [4]string{"33.33", "9007199254740993", "9007199254740995", "9007199254740994.0"}},
		{"日期", "DATE", 3, [4]string{"0.00", "2024-12-12", "2024-12-14", "2024-12-13 00:00:00"}},
		{"标志", "BOOLEAN", 2, [4]string{"33.33", "false", "true", ""}},
		{"小数", "DOUBLE", 3, [4]string{"0.00", "1.5", "5.5", "3.5"}},
		{"名称", "VARCHAR", 2, [4]string{"0.00", "一", "二", ""}},
		{"空列", "VARCHAR", 0, [4]string{"100.00", "", "", ""}},
	} {
		col := stats.Stats.Columns[i]
		if col.Name != want.name || col.Type != want.typ || col.Distinct != want.distinct {
			t.Fatal(col)
		}
		for j, s := range []*string{col.Nulls, col.Min, col.Max, col.Avg} {
			if (s == nil) != (want.cells[j] == "") || s != nil && *s != want.cells[j] {
				t.Fatalf("column %d summary %d: expected %q", i, j, want.cells[j])
			}
		}
	}
	long := strings.Repeat("值", 70)
	put("素材/预览.csv", []byte("id,详细\n"+strings.Repeat("1,"+long+"\n", 24)))
	p = run("preview", "详细\n"+strings.Repeat(long+"\n", 24), "素材/预览.csv", "SELECT 详细 FROM 表")
	if p.Rows != 24 || len(p.Preview) != 20 || *p.Preview[19][0] != strings.Repeat("值", 64) {
		t.Fatal(p)
	}
	put("素材/零.csv", []byte("空,日期\n"))
	zero, err := f.perform(ctx, "zero", station.TaskRequest{Task: "表格统计", Args: []string{"素材/零.csv"}})
	if err != nil || zero.Stats == nil || zero.Stats.Rows != 0 || len(zero.Stats.Columns) != 2 {
		t.Fatal(err, zero.Stats)
	}
	if dir := os.Getenv("WSCOMPUTE_DOC_TOOLS"); dir != "" {
		if err = f.UseWindowsTools(dir); err != nil {
			t.Fatal(err)
		}
		run("all", "地区,rate\n西区,0.5\n", b, c, "SELECT 地区, rate FROM 表1 JOIN 表2 USING(id)")
	}
	put("素材/坏.parquet", []byte("PAR1"))
	for _, args := range [][]string{
		{a, "SELECT id FROM 表; SELECT * FROM 表"},
		{a, "SELECT * FROM read_parquet('a.parquet')"},
		{a, "SELECT * FROM 表2"},
		{"素材/坏.parquet", "SELECT * FROM 表"},
	} {
		if _, err := f.query(ctx, "invalid", args); err == nil {
			t.Fatal(args)
		}
	}
	put("素材/多.csv", []byte("id\n"+strings.Repeat("1\n", 320)))
	put("素材/多.json", []byte(strings.Repeat("{\"id\":1}\n", 320)))
	if _, err = f.query(ctx, "large", []string{"素材/多.csv", "素材/多.json", "SELECT count(*) FROM 表1 JOIN 表2 USING(id)"}); !errors.Is(err, errTooLarge) {
		t.Fatal("cross product", err)
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = f.query(stop, "cancel", []string{a, "SELECT * FROM 表"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// Verify the size guard against the real COPY writer, including its default
// comment marker, embedded quotes, Unicode, CR, LF, empty strings and NULL.
func TestWindowsQueryCSVLimit(t *testing.T) {
	f := newTestFolder(t, 64<<20)
	if err := f.UseWindowsTableTool(os.Getenv("WSCOMPUTE_TABLE_TOOLS")); err != nil {
		t.Fatal(err)
	}
	w, err := f.workspace()
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	if err = w.root.WriteFile("empty.sql", nil, 0600); err != nil {
		t.Fatal(err)
	}
	const setup = duckLimits + "'output.csv'" + duckLock
	const values = "SELECT v0 FROM (VALUES ('a#b'), ('a,\"b'), ('中'), (' x'), (chr(13)), (chr(10)), (''), (NULL)) t(v0)"
	raw, err := w.duck(t.Context(), setup+"COPY ("+values+") TO 'output.csv' (HEADER false, DELIMITER ',');\n"+
		"SELECT sum("+duckCSVSize(0)+" + 1)::BIGINT AS n FROM ("+values+");\n")
	if err != nil {
		t.Fatal(err)
	}
	info, err := w.root.Stat("output.csv")
	var sizes []struct{ N int64 }
	if err != nil || json.Unmarshal(raw, &sizes) != nil || len(sizes) != 1 || sizes[0].N != info.Size() {
		t.Fatal("CSV byte estimate", info, err, string(raw))
	}
	if err := w.root.Remove("output.csv"); err != nil {
		t.Fatal(err)
	}

	// 16384 rows of 2048 bytes, with two bytes reserved for the Go header.
	m := selectRE.FindStringSubmatch("SELECT * FROM 表")
	sql, _, err := duckPlan(t.Context(), []relation{{columns: []string{"v"}}}, m)
	if err != nil {
		t.Fatal(err)
	}
	generate := func(first string) error {
		_, err := w.duck(t.Context(), setup+"CREATE TEMP VIEW a AS SELECT repeat('x',IF(i=0,"+first+",2047)) AS v FROM range(16384) t(i);\n"+sql)
		return err
	}
	if err := generate("2046"); !errors.Is(err, errTooLarge) {
		t.Fatalf("expected rejection one byte over limit, got %v", err)
	}
	if _, err := w.root.Stat("output.csv"); !os.IsNotExist(err) {
		t.Fatal("unexpected COPY before the size check", err)
	}
	if err := generate("2045"); err != nil {
		t.Fatal(err)
	}
	info, err = w.root.Stat("output.csv")
	if err != nil || info.Size()+2 != queryOutputBytes {
		t.Fatal(info, err)
	}
}
