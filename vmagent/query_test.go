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
