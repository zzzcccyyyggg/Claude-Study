package vmagent

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/station"
)

func TestQueryExtremaTextAndDates(t *testing.T) {
	f := newTestFolder(t, -1)
	const file = "素材/发货.csv"
	const data = "城市,日期,金额\n成都,2025-12-12,9007199254740993\n北京,2024-03-08,9007199254740995\n杭州,,\n"
	if err := f.desktop.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	const sql = "SELECT min(城市), max(城市), min(日期) AS 最早, max(日期) AS 最晚, min(金额), max(金额) FROM 表"
	const csv = "min(城市),max(城市),最早,最晚,min(金额),max(金额)\n北京,杭州,2024-03-08,2025-12-12,9007199254740993,9007199254740995\n"
	q := queryCellRun(t, f, "extrema", csv, file, sql)
	checkQueryCells(t, q, `[["北京","杭州","2024-03-08","2025-12-12","9007199254740993","9007199254740995"]]`)
}

func TestQueryExtremaWholeColumn(t *testing.T) {
	f := newTestFolder(t, -1)
	const file = "素材/批次.csv"
	const data = "组,批次\nA,2\nA,10\nB,待定\nB,3\nC,\n"
	if err := f.desktop.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	const sql = "SELECT 组, min(批次) AS 首批, max(批次) AS 尾批, count(批次) AS 数量 FROM 表 GROUP BY 1"
	const head = "组,首批,尾批,数量\n"
	q := queryCellRun(t, f, "limit", head+"A,10,2,2\n", file, sql+" LIMIT 1")
	checkQueryCells(t, q, `[["A","10","2","2"]]`)
	q = queryCellRun(t, f, "group", head+"A,10,2,2\nB,3,待定,2\nC,,,0\n", file, sql)
	checkQueryCells(t, q, `[["A","10","2","2"],["B","3","待定","2"],["C",null,null,"0"]]`)
}

func TestQueryExtremaJSONCells(t *testing.T) {
	const records = `{"组":"a","值":""}
{"组":"a","值":null}
{"组":"a","值":"正"}
{"组":"b","值":null}
{"组":"c","值":"NULL"}
{"组":"d","值":""}`
	const sql = "SELECT 组, min(值) AS 下界, max(值) AS 上界, count(值) AS 有值 FROM 表 GROUP BY 组"
	for _, ext := range []string{".json", ".jsonl", ".ndjson"} {
		t.Run(ext, func(t *testing.T) {
			f := newTestFolder(t, -1)
			file, data := "素材/记录"+ext, records
			if ext == ".json" {
				data = "[" + strings.ReplaceAll(records, "\n", ",") + "]"
			}
			if err := f.desktop.WriteFile(file, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			const csv = "组,下界,上界,有值\na,\"\",正,2\nb,,,0\nc,NULL,NULL,1\nd,\"\",\"\",1\n"
			q := queryCellRun(t, f, "json", csv, file, sql)
			checkQueryCells(t, q, `[["a","","正","2"],["b",null,null,"0"],["c","NULL","NULL","1"],["d","","","1"]]`)
		})
	}
}

func TestQueryExtremaJSONNUL(t *testing.T) {
	for _, tc := range []struct{ name, data, sql string }{
		{"cell.json", `[{"值":"a\u0000b"}]`, "SELECT min(值) FROM 表"},
		{"header.jsonl", `{"值\u0000":1}`, "SELECT * FROM 表"},
		{"late.ndjson", "{\"值\":1}\n" + `{"值":"` + strings.Repeat("字", 64) + `\u0000"}`, "SELECT 值 FROM 表 LIMIT 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestFolder(t, -1)
			file := "素材/" + tc.name
			if err := f.desktop.WriteFile(file, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			out, err := f.query(t.Context(), "nul", []string{file, tc.sql})
			if err == nil {
				_ = out.Finish(false)
			}
			if !errors.Is(err, errTable) || out.Query != nil || out.Output != nil || f.AddedBytes() != 0 {
				t.Fatal("unexpected query receipt", out, err)
			}
			if _, err := f.desktop.Stat("成果/query-nul.csv"); !os.IsNotExist(err) {
				t.Fatal("unexpected publication", err)
			}
		})
	}
	t.Run("unicode", func(t *testing.T) {
		f := newTestFolder(t, -1)
		const file = "素材/字符.json"
		const data = `[{"\u503c":"\\u0000"},{"值":"\u4e2d\ud83d\ude80e\u0301"}]`
		if err := f.desktop.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		const word = "中🚀e\u0301"
		const csv = "首,末\n\\u0000," + word + "\n"
		q := queryCellRun(t, f, "text", csv, file, "SELECT min(值) AS 首, max(值) AS 末 FROM 表")
		checkQueryCells(t, q, `[["\\u0000","`+word+`"]]`)
		r, err := f.loadTable(t.Context(), "成果/query-text.csv")
		if err != nil || len(r.rows) != 1 || !slices.Equal(r.rows[0], []string{`\u0000`, word}) {
			t.Fatal("CSV round trip", r.rows, err)
		}
	})
}

func TestQueryExtremaJoinSources(t *testing.T) {
	f := newTestFolder(t, -1)
	const left, right = "素材/左.csv", "素材/右.json"
	// Only the two numeric-looking rows match. The other source rows
	// still determine the types. The shared key comes from the left.
	const a = "id,批次\n2,10\n10,2\n3,待定\n"
	const b = `[{"id":"10","订单":"10","备注":""},{"id":"2","订单":"2","备注":null},{"id":"x","订单":"取消","备注":"文本"}]`
	for file, data := range map[string]string{left: a, right: b} {
		if err := f.desktop.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const sql = "SELECT min(ID), max(id), min(批次), max(批次), min(订单), max(订单), min(备注), max(备注) FROM 表1 JOIN 表2 USING(id)"
	const head = "min(id),max(id),min(批次),max(批次),min(订单),max(订单),min(备注),max(备注)\n"
	q := queryCellRun(t, f, "joined", head+"2,10,10,2,10,2,\"\",\"\"\n", left, right, sql)
	checkQueryCells(t, q, `[["2","10","10","2","10","2","",""]]`)
	if err := f.desktop.WriteFile(left, []byte("id,批次\n4,待定\n"), 0600); err != nil {
		t.Fatal(err)
	}
	q = queryCellRun(t, f, "none", head+",,,,,,,\n", left, right, sql)
	checkQueryCells(t, q, `[[null,null,null,null,null,null,null,null]]`)
	q = queryCellRun(t, f, "grouped", head, left, right, sql+" GROUP BY id")
	checkQueryCells(t, q, "[]")
}

func TestQueryExtremaGuards(t *testing.T) {
	f := newTestFolder(t, -1)
	const file = "素材/审阅.csv"
	for _, input := range []string{"NaN", "+Inf", "-Inf", "1e1000"} {
		for _, op := range []string{"min", "max"} {
			r := relation{columns: []string{"x"}, rows: [][]string{{"1"}, {input}}}
			if _, err := r.project(t.Context(), op+"(x)", "", 1); !errors.Is(err, errQuery) {
				t.Fatalf("%s accepted numeric %q, err=%v", op, input, err)
			}
		}
	}
	if err := f.desktop.WriteFile(file, []byte("名称\n北京\n成都\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"SELECT min(名称), sum(名称) FROM 表", "SELECT max(名称), avg(名称) FROM 表",
		"SELECT min(名称) AS x,max(名称) AS X FROM 表", "SELECT min(*) FROM 表",
		"SELECT min(名称) FROM 表; SELECT max(名称) FROM 表", "SELECT min(未知) FROM 表",
		"SELECT min(名称) FROM 表 GROUP BY 1", "SELECT min(名称) FROM 表 ORDER BY 名称",
	} {
		out, err := f.query(t.Context(), "invalid", []string{file, sql})
		if !errors.Is(err, errQuery) || out.Query != nil || out.Output != nil {
			t.Fatalf("invalid projection %q, output=%v err=%v", sql, out, err)
		}
	}
	if _, err := f.desktop.Stat("成果/query-invalid.csv"); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	r := relation{columns: []string{"名称"}, rows: [][]string{{"成都"}}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.textExtrema(ctx, []selection{{field: 0, op: "max"}}, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestQueryExtremaDesktopPlan(t *testing.T) {
	const sql = "SELECT min(名称) AS 最早, max(日期) AS 最晚 FROM 表"
	m := selectRE.FindStringSubmatch(sql)
	plan, names, err := duckPlan(t.Context(), []relation{{columns: []string{"名称", "日期"}}}, m)
	if err != nil || !slices.Equal(names, []string{"最早", "最晚"}) ||
		!strings.Contains(plan, "min(l0) AS v0,max(l1) AS v1") || strings.Contains(plan, "名称") {
		t.Fatal(plan, names, err)
	}
}

func TestQueryExtremaWaitReceipt(t *testing.T) {
	const file = "素材/订单.csv"
	const data = "组,地区\nA,成都\nA,北京\nB,\n"
	const sql = "SELECT 组, min(地区) AS 首, max(地区) AS 末 FROM 表 GROUP BY 1"
	const csv = "组,首,末\nA,北京,成都\nB,,\n"
	for _, delta := range []int{-1, 0} {
		t.Run(strconv.Itoa(delta), func(t *testing.T) {
			f := newTestFolder(t, int64(len(csv)+delta))
			if err := f.desktop.WriteFile(file, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			j := NewFixedJobs(f, 1)
			defer j.Close()
			row, err := j.submit(station.TaskRequest{Task: "表格查询", Args: []string{file, sql}})
			if err != nil {
				t.Fatal(err)
			}
			job := waitFixed(t, row)
			req, err := proto.NewMsg("wait", 92, station.TaskAction{ID: job.ID})
			if err != nil {
				t.Fatal(err)
			}
			reply, err := j.Handle(t.Context(), req)
			var got station.JobInfo
			if err != nil || reply.ID != req.ID || reply.Decode(&got) != nil || got.ID != job.ID || got.Task != "表格查询" {
				t.Fatal(err, reply.T, got)
			}
			want := "成果/query-" + job.ID + ".csv"
			body, err := f.desktop.ReadFile(want)
			if delta < 0 {
				if got.State != "failed" || got.Query != nil || got.Output != nil || !os.IsNotExist(err) || f.AddedBytes() != 0 {
					t.Fatal("unexpected partial publication", got, err, f.AddedBytes())
				}
				return
			}
			if got.State != "done" || got.Query == nil || got.Output == nil || got.Output.Path != want ||
				got.Output.Bytes != int64(len(csv)) || f.AddedBytes() != int64(len(csv)) || err != nil || string(body) != csv {
				t.Fatal("wrong receipt", got, err, string(body), f.AddedBytes())
			}
			checkQueryCells(t, got.Query, `[["A","北京","成都"],["B",null,null]]`)
		})
	}
}

func TestQueryExtremaPreserveCSV(t *testing.T) {
	f := newTestFolder(t, -1)
	const file = "素材/名称.csv"
	prefix := strings.Repeat("山", 64)
	long := prefix + "色"
	const sql = "SELECT min(名称) AS 首, max(名称) AS 末 FROM 表"
	input := "名称\n" + long + "\n\"a,b\"\"c\nd\"\n" + prefix + "水\n"
	if err := f.desktop.WriteFile(file, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	q := queryCellRun(t, f, "quoted", "首,末\n\"a,b\"\"c\nd\","+long+"\n", file, sql)
	checkQueryCells(t, q, `[["a,b\"c\nd","`+prefix+`"]]`)
	q = queryCellRun(t, f, "limit0", "首,末\n", file, sql+" LIMIT 0")
	checkQueryCells(t, q, "[]")
}
