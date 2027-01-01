package vmagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/station"
)

func queryCellRun(t *testing.T, f *FolderService, id, want string, args ...string) *station.CSVQuery {
	t.Helper()
	r, err := f.query(t.Context(), id, args)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Finish(true); err != nil {
		t.Fatal(err)
	}
	if r.Output == nil || r.Query == nil || r.Output.Path != "成果/query-"+id+".csv" {
		t.Fatal("missing query result", r)
	}
	raw, err := f.desktop.ReadFile(r.Output.Path)
	if err != nil || string(raw) != want || r.Output.Bytes != int64(len(want)) {
		t.Errorf("%s CSV=%q (%d bytes), want %q (%d bytes), err=%v", id, raw, r.Output.Bytes, want, len(want), err)
	}
	return r.Query
}

func checkQueryCells(t *testing.T, q *station.CSVQuery, want string) {
	t.Helper()
	raw, err := json.Marshal(q.Preview)
	if err != nil || string(raw) != want || q.Rows != int64(len(q.Preview)) {
		t.Errorf("preview %s, total rows=%d, want %s, err=%v", raw, q.Rows, want, err)
	}
}

func TestQueryCellsJSON(t *testing.T) {
	const records = `{"id":1,"备注":""}
{"备注":null,"id":2}
{"id":3,"备注":"正常"}`
	for _, ext := range []string{".json", ".jsonl", ".ndjson"} {
		t.Run(ext, func(t *testing.T) {
			f := newTestFolder(t, -1)
			name, data := "素材/记录"+ext, records
			if ext == ".json" {
				data = "[" + strings.ReplaceAll(data, "\n", ",") + "]"
			}
			if err := f.desktop.WriteFile(name, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			q := queryCellRun(t, f, "rows", "备注,id\n\"\",1\n,2\n正常,3\n", name, "SELECT 备注, id FROM 表")
			checkQueryCells(t, q, `[["","1"],[null,"2"],["正常","3"]]`)
			q = queryCellRun(t, f, "count", "全部,有值\n3,2\n", name, "SELECT count(*) AS 全部, count(备注) AS 有值 FROM 表")
			checkQueryCells(t, q, `[["3","2"]]`)
			q = queryCellRun(t, f, "groups", "备注,n,c\n\"\",1,1\n,1,0\n正常,1,1\n", name, "SELECT 备注, count(*) AS n, count(备注) AS c FROM 表 GROUP BY 1")
			checkQueryCells(t, q, `[["","1","1"],[null,"1","0"],["正常","1","1"]]`)
		})
	}
}

func TestQueryCellsJoin(t *testing.T) {
	f := newTestFolder(t, -1)
	a, b := "素材/左.json", "素材/右.json"
	for name, data := range map[string]string{
		a: `[{"键":"","甲":""},{"键":null,"甲":"不匹配"},{"键":"abc","甲":null}]`,
		b: `[{"乙":"","键":"","丙":null},{"乙":"同键","键":"","丙":""},{"乙":"不匹配","键":null,"丙":"无"},{"乙":"","键":"abc","丙":""}]`,
	} {
		if err := f.desktop.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const src = " FROM 表1 JOIN 表2 USING (键)"
	q := queryCellRun(t, f, "join", "键,甲,乙,丙\n\"\",\"\",\"\",\n\"\",\"\",同键,\"\"\nabc,,\"\",\"\"\n", a, b, "SELECT *"+src)
	checkQueryCells(t, q, `[["","","",null],["","","同键",""],["abc",null,"",""]]`)
	q = queryCellRun(t, f, "counts", "键,a,b,c\n\"\",2,2,1\nabc,0,1,1\n", a, b, "SELECT 键, count(甲) AS a, count(乙) AS b, count(丙) AS c"+src+" GROUP BY 键")
	checkQueryCells(t, q, `[["","2","2","1"],["abc","0","1","1"]]`)
}

func TestQueryCellsAliases(t *testing.T) {
	f := newTestFolder(t, -1)
	const input = "素材/销量.csv"
	if e := f.desktop.WriteFile(input, []byte("金额\n1\n"), 0600); e != nil {
		t.Fatal(e)
	}
	for _, n := range []int{127, 128, 129} {
		name := strings.Repeat("计", n-1) + "量"
		q := queryCellRun(t, f, strconv.Itoa(n), name+"\n1\n", input, "SELECT 金额 AS "+name+" FROM 表")
		if !slices.Equal(q.Columns, []string{string([]rune(name)[:min(n, 128)])}) {
			t.Fatal(q.Columns)
		}
		checkQueryCells(t, q, `[["1"]]`)
	}
	prefix := strings.Repeat("列", 128)
	sql := "SELECT 金额 AS " + prefix + "甲, 金额 AS " + prefix + "乙 FROM 表 LIMIT 0"
	q := queryCellRun(t, f, "zero", prefix+"甲,"+prefix+"乙\n", input, sql)
	if !slices.Equal(q.Columns, []string{prefix, prefix}) {
		t.Fatal(q.Columns)
	}
	checkQueryCells(t, q, "[]")
	for _, bad := range []string{
		strings.Replace(sql, "乙", "甲", 1),
		"SELECT 金额 AS " + strings.Repeat("列", 3000) + " FROM 表",
		"SELECT 金额 AS " + prefix + "a, 金额 AS " + prefix + "A FROM 表",
	} {
		if _, err := f.query(t.Context(), "bad", []string{input, bad}); err == nil {
			t.Fatal("accepted invalid query")
		}
		if _, err := f.desktop.Stat("成果/query-bad.csv"); !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if _, err := parseQueryTable(t.Context(), []byte(prefix+"长\nx\n"), ".csv"); !errors.Is(err, errTable) {
		t.Fatal("input name length changed", err)
	}
}

func TestQueryCellsPreviewPlan(t *testing.T) {
	prefix := strings.Repeat("甲", 128)
	name := prefix + "乙"
	m := selectRE.FindStringSubmatch("SELECT v AS " + name + " FROM 表")
	sql, names, err := duckPlan(t.Context(), []relation{{columns: []string{"v"}}}, m)
	if err != nil || strings.Contains(sql, prefix) || !slices.Equal(names, []string{name}) {
		t.Fatal(names, err)
	}
	raw := []byte(`[{"n":2}][{"v":[""]},{"v":[null]}]`)
	q, err := duckPreview(raw, names)
	if err != nil || !slices.Equal(q.Columns, []string{prefix}) {
		t.Fatal(q, err)
	}
	checkQueryCells(t, q, `[[""],[null]]`)
	h, err := queryHeader(names)
	if err != nil || !bytes.Equal(h, []byte(name+"\n")) || !strings.Contains(sql, ">"+strconv.Itoa(queryOutputBytes-len(h))+",") {
		t.Fatal("full CSV header budget", err)
	}
}

func TestQueryCellsCSVCompatibility(t *testing.T) {
	f := newTestFolder(t, -1)
	const csvName = "素材/已有.csv"
	const jsonName = "素材/补充.json"
	const input = "id,金额,文本\n1,,\"a,b\"\n2,\"\",\"原文\"\"引号\"\n3,8,\"分\n行\"\n4,3,\" 前缀\"\n"
	const extra = `[{"id":1,"标记":""},{"id":2,"标记":null},{"id":3,"标记":"NULL"},{"id":4,"标记":""}]`
	for name, data := range map[string]string{csvName: input, jsonName: extra} {
		if e := f.desktop.WriteFile(name, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	// A blank CSV field remains NULL with or without quotes. JSON supplies
	// the explicit empty text that requires special output quoting.
	const ordinary = "id,金额,文本\n1,,\"a,b\"\n2,,\"原文\"\"引号\"\n3,8,\"分\n行\"\n4,3,\" 前缀\"\n"
	q := queryCellRun(t, f, "plain", ordinary, csvName, "SELECT * FROM 表")
	checkQueryCells(t, q, `[["1",null,"a,b"],["2",null,"原文\"引号"],["3","8","分\n行"],["4","3"," 前缀"]]`)
	const joined = "id,金额,文本,标记\n1,,\"a,b\",\"\"\n2,,\"原文\"\"引号\",\n3,8,\"分\n行\",NULL\n4,3,\" 前缀\",\"\"\n"
	const sqlFrom = " FROM 表1 JOIN 表2 USING (id)"
	q = queryCellRun(t, f, "mixed", joined, csvName, jsonName, "SELECT *"+sqlFrom)
	checkQueryCells(t, q, `[["1",null,"a,b",""],["2",null,"原文\"引号",null],["3","8","分\n行","NULL"],["4","3"," 前缀",""]]`)
	q = queryCellRun(t, f, "sum", "a,b,c\n11,2,3\n", csvName, jsonName, "SELECT sum(金额) AS a, count(金额) AS b, count(标记) AS c"+sqlFrom)
	checkQueryCells(t, q, `[["11","2","3"]]`)
}

func TestQueryCellsLimits(t *testing.T) {
	f := newTestFolder(t, -1)
	const name = "素材/边界.json"
	data := strings.Repeat("{\"备注\":\"\"}\n", 21) + "{\"备注\":null}\n"
	if err := f.desktop.WriteFile(name, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	// Full CSV header counts toward the output budget, even though the
	// receipt shows only 128 characters and the first 20 records.
	const left, right = "SELECT 备注 AS ", " FROM 表"
	alias := strings.Repeat("v", (8<<10)-len(left)-len(right))
	q := queryCellRun(t, f, "limit", alias+"\n"+strings.Repeat("\"\"\n", 21)+"\n", name, left+alias+right)
	if !slices.Equal(q.Columns, []string{alias[:128]}) || q.Rows != 22 || len(q.Preview) != 20 {
		t.Fatal(q)
	}
	for _, row := range q.Preview {
		if len(row) != 1 || row[0] == nil || *row[0] != "" {
			t.Fatal(row)
		}
	}
	if _, err := f.query(t.Context(), "large", []string{name, left + alias + "x" + right}); err != errQuery {
		t.Fatal("accepted overlong SQL", err)
	}
	if _, err := f.query(t.Context(), "number", []string{name, "SELECT sum(备注) FROM 表"}); err != errQuery {
		t.Fatal("accepted empty text as a number", err)
	}
	r, err := parseQueryTable(t.Context(), []byte(`[{"v":""},{"v":null}]`), ".json")
	if err != nil {
		t.Fatal(err)
	}
	const want = "v\n\"\"\n\n"
	for _, max := range []int{1, len(want) - 1, len(want)} {
		var buf bytes.Buffer
		w := &taskWriter{ctx: t.Context(), w: &buf, max: int64(max)}
		err := r.writeQueryCSV(t.Context(), w)
		if max == len(want) {
			if err != nil || buf.String() != want {
				t.Fatal(buf.String(), err)
			}
		} else if err != errTooLarge || buf.Len() > max {
			t.Fatal("size guard", max, buf.Len(), err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var buf bytes.Buffer
	if err := r.writeQueryCSV(ctx, &buf); !errors.Is(err, context.Canceled) || buf.Len() != 0 {
		t.Fatal("canceled write", err, buf.Len())
	}
}

func TestQueryCellsWideJoin(t *testing.T) {
	// A 127-column intermediate join can project a small subset and retain
	// empty text and NULL on either side of the 64-column boundary.
	var sides [2]relation
	for i := range sides {
		side := &sides[i]
		side.columns = []string{"id"}
		for n := 1; n < 64; n++ {
			side.columns = append(side.columns, []string{"a", "b"}[i]+strconv.Itoa(n))
		}
		row := make([]queryCell, 64)
		row[0] = queryCell{"x", true}
		row[63] = queryCell{"", true}
		if err := side.addCells(row); err != nil {
			t.Fatal(err)
		}
	}
	joined, err := sides[0].join(t.Context(), sides[1], "id")
	if err != nil || len(joined.columns) != 127 {
		t.Fatal(err)
	}
	q, err := joined.project(t.Context(), "b63,a62,a63,b62", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := q.writeQueryCSV(t.Context(), &buf); err != nil || buf.String() != "b63,a62,a63,b62\n\"\",,\"\",\n" {
		t.Fatal(buf.String(), err)
	}
	if _, err = joined.project(t.Context(), "*", "", 1); err != errQuery {
		t.Fatal("accepted 127 output columns", err)
	}
}

func TestQueryCellsFixedReceipt(t *testing.T) {
	const input = "素材/数据.json"
	const data = `[{"值":""},{"值":null}]`
	prefix := strings.Repeat("名", 128)
	full := prefix + "称"
	want := full + "\n\"\"\n\n"
	for _, extra := range []int{-1, 0} {
		t.Run(strconv.Itoa(extra), func(t *testing.T) {
			f := newTestFolder(t, int64(len(want)+extra))
			if err := f.desktop.WriteFile(input, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			j := NewFixedJobs(f, 1)
			defer j.Close()
			v, err := j.submit(station.TaskRequest{Task: "表格查询", Args: []string{input, "SELECT 值 AS " + full + " FROM 表"}})
			if err != nil {
				t.Fatal(err)
			}
			job := waitFixed(t, v)
			msg, err := proto.NewMsg("wait", 54, station.TaskAction{ID: job.ID})
			if err != nil {
				t.Fatal(err)
			}
			reply, err := j.Handle(t.Context(), msg)
			var got station.JobInfo
			if err != nil || reply.ID != 54 || reply.Decode(&got) != nil || got.ID != job.ID || got.State != job.State {
				t.Fatal("invalid wait receipt", err, reply.T, got)
			}
			dir, err := f.desktop.Open("成果")
			if err != nil {
				t.Fatal(err)
			}
			files, err := dir.ReadDir(-1)
			dir.Close()
			if err != nil {
				t.Fatal(err)
			}
			if extra < 0 {
				if got.State != "failed" || got.Output != nil || got.Query != nil || len(files) != 0 || f.AddedBytes() != 0 {
					t.Fatal("over-quota result published", got, files, f.AddedBytes())
				}
				return
			}
			if got.State != "done" || got.Output == nil || got.Output.Bytes != int64(len(want)) || got.Query == nil || !slices.Equal(got.Query.Columns, []string{prefix}) || len(files) != 1 || f.AddedBytes() != int64(len(want)) {
				t.Fatal("unexpected result", got, files, f.AddedBytes())
			}
			checkQueryCells(t, got.Query, `[[""],[null]]`)
			body, err := f.desktop.ReadFile(got.Output.Path)
			if err != nil || string(body) != want {
				t.Fatal(string(body), err)
			}
		})
	}
}
