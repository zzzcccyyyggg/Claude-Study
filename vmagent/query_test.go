package vmagent

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestQueryAggregateAndJoin(t *testing.T) {
	f := newTestFolder(t, -1)
	write := func(name, data string) {
		if e := f.desktop.WriteFile(name, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	a, b, c := "素材/销量.csv", "项目/地区.json", "项目/城市.jsonl"
	write(a, "地区,销量\n成都,2\n北京,4\n成都,6\n北京,\n")
	write(b, `[{"地区":"北京","区号":10},{"区号":28,"地区":"成都"}]`)
	write(c, "{\"地区\":\"成都\",\"编号\":1}\n{\"地区\":\"北京\",\"编号\":2}\n")
	run := func(name string, inputs []string, sql, want string) {
		t.Helper()
		result, e := f.query(t.Context(), name, append(inputs, sql))
		if e != nil {
			t.Fatal(sql, e)
		}
		if e = result.Finish(true); e != nil {
			t.Fatal(sql, e)
		}
		raw, e := f.desktop.ReadFile(result.Output.Path)
		if e != nil || string(raw) != want || int64(len(raw)) != result.Output.Bytes {
			t.Fatal(sql, string(raw), e)
		}
	}
	run("1", []string{a}, "SELECT 地区, sum(销量) FROM 表 GROUP BY 1", "地区,sum(销量)\n成都,8\n北京,4\n")
	run("2", []string{a, b}, "SELECT * FROM 表1 JOIN 表2 USING (地区)", "地区,销量,区号\n成都,2,28\n北京,4,10\n成都,6,28\n北京,,10\n")
	run("3", []string{a, c}, "select 编号 as 序号,avg(销量) as 平均,min(销量),max(销量),count(*),count(销量) from 表1 inner join 表2 using(地区) group by 编号 limit 1;", "序号,平均,min(销量),max(销量),count(*),count(销量)\n1,4,2,6,2,2\n")
	run("4", []string{a}, "SELECT * FROM 表 LIMIT 0", "地区,销量\n")
	for _, sql := range []string{"SELECT * FROM 表1;SELECT * FROM 表", "SELECT 1", "SELECT * FROM 表2", "SELECT 地区,sum(销量) FROM 表", "SELECT * FROM 表 GROUP BY 0", "SELECT * FROM 表 JOIN 表1 USING(x)", "SELECT * FROM read_csv('p')", "SELECT sum(地区) FROM 表"} {
		if _, e := f.query(t.Context(), "bad", []string{a, sql}); e == nil {
			t.Fatal(sql)
		}
	}
	if _, e := f.desktop.Stat("成果/query-bad.csv"); !os.IsNotExist(e) {
		t.Fatal("partial output")
	}
}
func TestQueryPreviewAndJSON(t *testing.T) {
	f := newTestFolder(t, -1)
	a := "项目/a.csv"
	text := strings.Repeat("长", 65)
	if e := f.desktop.WriteFile(a, []byte("姓名,地址\n"+strings.Repeat(text+",\n", 24)), 0600); e != nil {
		t.Fatal(e)
	}
	r, e := f.query(t.Context(), "1", []string{a, "SELECT * FROM 表"})
	if e != nil {
		t.Fatal(e)
	}
	defer r.Finish(false)
	p := r.Query.Preview
	if r.Query.Rows != 24 || !slices.Equal(r.Query.Columns, []string{"姓名", "地址"}) || len(p) != 20 || len([]rune(*p[0][0])) != 64 || p[0][1] != nil {
		t.Fatal(r.Query)
	}
	for _, s := range []string{"[]", "[[1]]", `[{"x":{} }]`, `[{"x":1,"x":2}]`, `[{"x":1},{"v":2}]`, `[{"x":1}]1`} {
		var d relation
		if d.readJSON(context.Background(), []byte(s), true) == nil {
			t.Fatal(s)
		}
	}
}

func TestQueryIntegerSum(t *testing.T) {
	f := newTestFolder(t, -1)
	const name = "素材/总额.csv"
	const data = "组,金额\na,9007199254740993\na,\na,2\nb,9223372036854775807\nb,1\nc,-9223372036854775808\nc,-2\nd,1.25\nd,-3.75\ne,\nf,9007199254740993\nf,1.5\n"
	if err := f.desktop.WriteFile(name, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := f.query(t.Context(), "sum", []string{name, "SELECT 组, sum(金额) AS 总额 FROM 表 GROUP BY 1"})
	if err != nil {
		t.Fatal(err)
	}
	if err = out.Finish(true); err != nil {
		t.Fatal(err)
	}
	buf, err := f.desktop.ReadFile(out.Output.Path)
	const want = "组,总额\na,9007199254740995\nb,9223372036854775808\nc,-9223372036854775810\nd,-2.5\ne,\nf,9007199254740994\n"
	if err != nil || string(buf) != want || *out.Query.Preview[0][1] != "9007199254740995" || out.Query.Preview[4][1] != nil {
		t.Fatal(string(buf), err)
	}
}

func TestQueryDesktopProjection(t *testing.T) {
	headers := []relation{{columns: []string{"编号", "金额"}}, {columns: []string{"编号", "地区"}}}
	m := selectRE.FindStringSubmatch("select 地区, sum(金额) as 合计 from 表1 join 表2 using(编号) group by 1 limit 9")
	sql, names, err := duckPlan(t.Context(), headers, m)
	if err != nil || !slices.Equal(names, []string{"地区", "合计"}) || !strings.Contains(sql, "sum(l1)") || !strings.Contains(sql, "GROUP BY r1 LIMIT 9") {
		t.Fatal(sql, names, err)
	}
	for _, s := range []string{"地区", "金额", "合计", "编号", m[0]} {
		if strings.Contains(sql, s) {
			t.Fatal(s)
		}
	}
	header := "a;'\n.fake command"
	m = selectRE.FindStringSubmatch("SELECT * FROM 表")
	sql, names, err = duckPlan(t.Context(), []relation{{columns: []string{header}}}, m)
	if err != nil || strings.Contains(sql, "fake") || !slices.Equal(names, []string{header}) {
		t.Fatal(sql, names, err)
	}
	for _, expr := range []string{"100", "version()", "sum(编号) OVER()", "任意列", "* EXCLUDE (编号)", "编号 as 结果, 金额 as 结果"} {
		m = selectRE.FindStringSubmatch("SELECT " + expr + " FROM 表")
		if _, _, err = duckPlan(t.Context(), headers[:1], m); err == nil {
			t.Fatal(expr)
		}
	}
	for _, s := range []string{`[{"n":1}]`, `[{"n":1}][{"v":[null,"unmatched"]}]`, `[{"n":0}][][]`, `[{"n":-1}]`, `[{"n":1}][{"v":["` + strings.Repeat("a", 65) + `"]}]`} {
		if _, err := duckPreview([]byte(s), names); err == nil {
			t.Fatal(s)
		}
	}
}
