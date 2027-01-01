package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"wscompute/station"
)

// Success text and failure messages evaluated by the four archived functions.
// docs/PC-TABLE-RECEIPTS.md includes the exact offline comparison.
const tableSourceCases = `[
{"name":"empty-name","key":"csv","value":{"rows":0,"columns":["","子,项","副本","副本"]},"text":"数据行数：0\n列名：[\"\", \"子,项\", \"副本\", \"副本\"]"},
{"name":"quotes","key":"csv","value":{"rows":33554432,"columns":["A&B<1>","引\"号","斜\\杠","\n\t\b\u001b\u0085\u202e\u00a0\u2066\udb40\udc10"]},"text":"数据行数：33554432\n列名：[\"A&B<1>\", \"引\\\"号\", \"斜\\\\杠\", \"\\n\\t\\b\\u001b\\u0085\\u202e\\u00a0\\u2066\\udb40\\udc10\"]"},
{"name":"absent","key":"csv","value":null,"error":"算力站没有返回表格概览"},
{"name":"no-rows","key":"csv","value":{"columns":["a"]},"error":"算力站返回的表格行数或列名不正确"},
{"name":"null-rows","key":"csv","value":{"rows":null,"columns":["a"]},"error":"算力站返回的表格行数或列名不正确"},
{"name":"null-name","key":"csv","value":{"rows":0,"columns":[null]},"error":"算力站返回的表格行数或列名不正确"},
{"name":"bool-rows","key":"csv","value":{"rows":false,"columns":["a"]},"error":"算力站返回的表格行数或列名不正确"},
{"name":"decimal-rows","key":"csv","value":{"rows":1.0,"columns":["a"]},"error":"算力站返回的表格行数或列名不正确"},
{"name":"too-many-rows","key":"csv","value":{"rows":33554433,"columns":["a"]},"error":"算力站返回的表格行数或列名不正确"},
{"name":"zero-columns","key":"csv","value":{"rows":0,"columns":[]},"error":"算力站返回的表格行数或列名不正确"},
{"name":"decimal","key":"stats","value":{"rows":4,"columns":[{"name":"金额\"","type":"DECIMAL(10, 2)","distinct":3,"nulls":"25.00","min":"0.00","max":"8.25","avg":"3.75"},{"name":"分类","type":"VARCHAR","distinct":0,"min":"","avg":null}]},"text":"数据行数：4\n  \"金额\\\"\"（DECIMAL(10, 2)）：不同值约 3，空值 25.00%，最小 \"0.00\"，最大 \"8.25\"，平均 \"3.75\"\n  \"分类\"（VARCHAR）：不同值约 0，最小 \"\""},
{"name":"absent-values","key":"stats","value":{"rows":0,"columns":[{"name":"n","type":"UINTEGER","distinct":33554432,"nulls":null}]},"text":"数据行数：0\n  \"n\"（UINTEGER）：不同值约 33554432"},
{"name":"escaped-percentage","key":"stats","value":{"rows":1,"columns":[{"name":"排序\u200f","type":"BIGINT","distinct":1,"nulls":"0\t\"%","max":"\u2028"}]},"text":"数据行数：1\n  \"排序\\u200f\"（BIGINT）：不同值约 1，空值 0\\t\\\"%%，最大 \"\\u2028\""},
{"name":"absent","key":"stats","value":[],"error":"算力站没有返回表格统计"},
{"name":"empty-name","key":"stats","value":{"rows":1,"columns":[{"name":"","type":"BIGINT","distinct":0}]},"error":"算力站返回的表格统计不正确"},
{"name":"lowercase","key":"stats","value":{"rows":0,"columns":[{"name":"n","type":"int","distinct":0}]},"error":"算力站返回的表格统计不正确"},
{"name":"no-distinct","key":"stats","value":{"rows":0,"columns":[{"name":"n","type":"INT"}]},"error":"算力站返回的表格统计不正确"},
{"name":"null-distinct","key":"stats","value":{"rows":0,"columns":[{"name":"n","type":"INT","distinct":null}]},"error":"算力站返回的表格统计不正确"},
{"name":"numeric-average","key":"stats","value":{"rows":0,"columns":[{"name":"n","type":"INT","distinct":1,"avg":0}]},"error":"算力站返回的表格统计不正确"},
{"name":"no-rows","key":"stats","value":{"columns":[{"name":"n","type":"INT","distinct":0}]},"error":"算力站返回的表格统计不正确"},
{"name":"null-empty-and-text","key":"query","value":{"rows":2,"columns":["字段,甲","值","状态"],"preview":[[null,"","NULL"],["一\r二","\u202e<>","🙂"]]},"text":"结果行数：2\n列名：[\"字段,甲\", \"值\", \"状态\"]\n  NULL  \"\"  \"NULL\"\n  \"一\\r二\"  \"\\u202e<>\"  \"🙂\""},
{"name":"zero","key":"query","value":{"rows":0,"columns":["列"],"preview":[]},"text":"结果行数：0\n列名：[\"列\"]"},
{"name":"partial","key":"query","value":{"rows":33554433,"columns":["项目"],"preview":[["0"],["1"],["2"],["3"],["4"],["5"],["6"],["7"],["8"],["9"],["10"],["11"],["12"],["13"],["14"],["15"],["16"],["17"],["18"],["19"]]},"text":"结果行数：33554433\n列名：[\"项目\"]\n  \"0\"\n  \"1\"\n  \"2\"\n  \"3\"\n  \"4\"\n  \"5\"\n  \"6\"\n  \"7\"\n  \"8\"\n  \"9\"\n  \"10\"\n  \"11\"\n  \"12\"\n  \"13\"\n  \"14\"\n  \"15\"\n  \"16\"\n  \"17\"\n  \"18\"\n  \"19\"\n（只显示前 20 行，全部结果在上面的 CSV 里，需要时用 pc get 取回）"},
{"name":"absent","key":"query","value":null,"error":"算力站没有返回查询结果"},
{"name":"empty-name","key":"query","value":{"rows":0,"columns":[""],"preview":[]},"error":"算力站返回的查询结果不正确"},
{"name":"null-preview","key":"query","value":{"rows":0,"columns":["a"],"preview":null},"error":"算力站返回的查询结果不正确"},
{"name":"no-preview","key":"query","value":{"rows":0,"columns":["a"]},"error":"算力站返回的查询结果不正确"},
{"name":"no-rows","key":"query","value":{"columns":["a"],"preview":[]},"error":"算力站返回的查询结果不正确"},
{"name":"missing-row","key":"query","value":{"rows":1,"columns":["a"],"preview":[]},"error":"算力站返回的查询结果不正确"},
{"name":"short-row","key":"query","value":{"rows":1,"columns":["a","b"],"preview":[["x"]]},"error":"算力站返回的查询结果不正确"},
{"name":"number-cell","key":"query","value":{"rows":1,"columns":["a"],"preview":[[1]]},"error":"算力站返回的查询结果不正确"},
{"name":"null-row","key":"query","value":{"rows":1,"columns":["a"],"preview":[null]},"error":"算力站返回的查询结果不正确"}
]`

func TestFixedTableSource(t *testing.T) {
	var cases []struct {
		Name, Key   string
		Value       json.RawMessage
		Text, Error string
	}
	if err := json.Unmarshal([]byte(tableSourceCases), &cases); err != nil || len(cases) != 32 {
		t.Fatal("invalid source cases", err)
	}
	tasks := map[string]string{"csv": "表格概览", "stats": "表格统计", "query": "表格查询"}
	for _, tc := range cases {
		t.Run(tc.Key+"-"+tc.Name, func(t *testing.T) {
			task := tasks[tc.Key]
			raw, err := json.Marshal(map[string]any{
				"task": task, "id": "s1", "state": "done", "step": "完成", tc.Key: tc.Value,
			})
			if err != nil {
				t.Fatal(err)
			}
			var job station.JobInfo
			// Some bad types also fail ordinary wire decoding. Still require the
			// raw helper to fail if given the remaining zero-valued struct fields.
			if err := json.Unmarshal(raw, &job); err != nil && tc.Error == "" {
				t.Fatal(err)
			}
			text, err := tableSummary(raw, job)
			if tc.Error != "" {
				if err == nil || err.Error() != tc.Error || text != "" {
					t.Fatalf("got %q %v, want %q", text, err, tc.Error)
				}
				return
			}
			if tc.Text == "" || text != tc.Text || err != nil {
				t.Fatalf("got %q %v, want %q", text, err, tc.Text)
			}
			if display, err := tableSummary(nil, job); display != tc.Text || err != nil {
				t.Fatalf("display changed: %q %v", display, err)
			}
		})
	}
}

func TestFixedTableLimits(t *testing.T) {
	name := strings.Repeat("🙂", 128)
	cell := strings.Repeat("值", 64)
	long := cell + "末"
	column := station.CSVColumnStats{Name: name, Type: strings.Repeat("A", 32), Distinct: 32 << 20, Nulls: &cell, Min: &cell, Max: &cell, Avg: &cell}
	stats := func(mut func(*station.CSVColumnStats)) station.JobInfo {
		c := column
		mut(&c)
		j := station.JobInfo{ID: "s1", State: "done", Task: "表格统计"}
		j.Stats = &station.CSVStats{Rows: 32 << 20, Columns: []station.CSVColumnStats{c}}
		return j
	}
	overview := func(rows int64, width int, s string) station.JobInfo {
		j := station.JobInfo{ID: "s1", State: "done", Task: "表格概览"}
		j.CSV = &station.CSVOverview{Rows: rows, Columns: make([]string, width)}
		for i := range j.CSV.Columns {
			j.CSV.Columns[i] = s
		}
		return j
	}
	query := func(rows int64, shown int, s string) station.JobInfo {
		j := station.JobInfo{ID: "s1", State: "done", Task: "表格查询"}
		j.Query = &station.CSVQuery{Rows: rows, Columns: []string{name}, Preview: make([][]*string, shown)}
		for i := range j.Query.Preview {
			j.Query.Preview[i] = []*string{&s}
		}
		return j
	}
	for _, tc := range []struct {
		name  string
		job   station.JobInfo
		valid bool
	}{
		{"overview-limits", overview(32<<20, 64, name), true},
		{"negative", overview(-1, 1, name), false},
		{"too-wide", overview(0, 65, name), false},
		{"long-name", overview(1, 1, name+"x"), false},
		{"stats-limits", stats(func(c *station.CSVColumnStats) {}), true},
		{"long-type", stats(func(c *station.CSVColumnStats) { c.Type += "A" }), false},
		{"type-punctuation", stats(func(c *station.CSVColumnStats) { c.Type = "BIGINT;" }), false},
		{"invalid-name", stats(func(c *station.CSVColumnStats) { c.Name += "x" }), false},
		{"negative-distinct", stats(func(c *station.CSVColumnStats) { c.Distinct = -1 }), false},
		{"high-distinct", stats(func(c *station.CSVColumnStats) { c.Distinct++ }), false},
		{"long-nulls", stats(func(c *station.CSVColumnStats) { c.Nulls = &long }), false},
		{"long-min", stats(func(c *station.CSVColumnStats) { c.Min = &long }), false},
		{"long-max", stats(func(c *station.CSVColumnStats) { c.Max = &long }), false},
		{"long-avg", stats(func(c *station.CSVColumnStats) { c.Avg = &long }), false},
		{"query-twenty", query(20, 20, cell), true},
		{"query-large", query(1<<63-1, 20, cell), true},
		{"query-negative", query(-1, 0, cell), false},
		{"query-too-many", query(21, 21, cell), false},
		{"query-short", query(21, 19, cell), false},
		{"query-long-cell", query(1, 1, long), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.job)
			if err != nil {
				t.Fatal(err)
			}
			for _, input := range []json.RawMessage{raw, nil} {
				text, err := tableSummary(input, tc.job)
				if (err == nil) != tc.valid || (text != "") != tc.valid {
					t.Fatalf("wrong result, size %d, err %v", len(text), err)
				}
				if tc.valid && tc.job.Query != nil && strings.Contains(text, "pc get") != (tc.job.Query.Rows > 20) {
					t.Fatal("wrong preview footer")
				}
			}
		})
	}
}

func TestFixedTableWire(t *testing.T) {
	// Each fixture is accepted by encoding/json and would give the same
	// display as an ordinary single-field result after type conversion.
	for _, tc := range []struct{ name, task, key, result string }{
		{"duplicate-rows", "表格概览", "csv", `{"rows":0,"rows":1,"columns":["a"]}`},
		{"aliased-columns", "表格概览", "csv", `{"rows":0,"COLUMNS":["a"]}`},
		{"aliased-distinct", "表格统计", "stats", `{"rows":1,"columns":[{"name":"a","type":"INT","Distinct":1}]}`},
		{"duplicate-null", "表格统计", "stats", `{"rows":1,"columns":[{"name":"a","type":"INT","distinct":1,"max":"3","max":null}]}`},
		{"duplicate-preview", "表格查询", "query", `{"rows":0,"columns":["a"],"preview":null,"preview":[]}`},
		{"aliased-preview", "表格查询", "query", `{"rows":0,"columns":["a"],"PREVIEW":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := json.RawMessage(fmt.Sprintf(`{"id":"s1","task":%q,"state":"done",%q:%s}`, tc.task, tc.key, tc.result))
			var job station.JobInfo
			if err := json.Unmarshal(raw, &job); err != nil {
				t.Fatal(err)
			}
			if s, e := tableSummary(nil, job); s == "" || e != nil {
				t.Fatal("invalid fixture", e)
			}
			if s, e := tableSummary(raw, job); s != "" || e == nil {
				t.Fatal("ambiguous result accepted")
			}
		})
	}
}

func TestFixedTableScope(t *testing.T) {
	for _, j := range []station.JobInfo{
		{ID: "vm-a", Task: "表格概览", State: "done"},
		{ID: "j", Task: "表格查询", State: "running"},
		{ID: "j", Task: "表格统计", State: "failed"},
		{ID: "j", Task: "表格概览", State: "cancelled"},
		{ID: "j", Task: "表格转Excel", State: "done"},
	} {
		if s, e := tableSummary(json.RawMessage("null"), j); s != "" || e != nil {
			t.Fatal("unrelated task affected", j.Task, j.State)
		}
	}
	job := station.JobInfo{ID: "j", State: "done", Task: "表格查询"}
	job.Query = &station.CSVQuery{Columns: []string{"a"}, Preview: [][]*string{}}
	job.Output = &station.OutputFile{Path: "not-a-path", Bytes: -1}
	raw, _ := json.Marshal(job)
	if s, e := tableSummary(raw, job); s != "结果行数：0\n列名：[\"a\"]" || e != nil {
		t.Fatal("output belongs to the separate result-file check", s, e)
	}
	job.Query.Columns[0] = "b"
	if s, e := tableSummary(raw, job); s != "" || e == nil {
		t.Fatal("accepted a different display result")
	}
	for _, key := range []string{"csv", "stats", "query"} {
		j := station.JobInfo{ID: "j", Task: map[string]string{"csv": "表格概览", "stats": "表格统计", "query": "表格查询"}[key], State: "done"}
		for _, in := range []json.RawMessage{nil, json.RawMessage(fmt.Sprintf("{\"id\":\"j\",\"state\":\"done\",\"task\":%q}", j.Task))} {
			if s, e := tableSummary(in, j); s != "" || e == nil || !strings.Contains(e.Error(), "没有返回") {
				t.Fatal("missing result treated as empty", key)
			}
		}
	}
}
