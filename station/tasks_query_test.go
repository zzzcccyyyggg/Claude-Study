package station

import (
	"slices"
	"strings"
	"testing"
)

// Validation here is lexical only. The query processor owns SQL semantics.
func TestTaskQueryArguments(t *testing.T) {
	paths := []string{"素材/a.CSV", "项目/b.Parquet", "素材/c.json", "素材/d.jsonl",
		"素材/e.NDJSON", "素材/甲/a.csv", "素材/乙/a.csv", "素材/a.CSV"}
	validate := func(files []string, sql string) error {
		return (TaskRequest{Task: "表格查询", Args: append(slices.Clone(files), sql)}).Validate()
	}
	limit := strings.Repeat("表", 2730) + "ab"
	for _, sql := range []string{"SELECT * FROM 表1 JOIN 表2 USING (地区)", "\r\n\t", "-", limit} {
		if err := validate(paths, sql); err != nil {
			t.Fatal(err)
		}
	}
	for _, sql := range []string{"", limit + "a", "a\x00", "a\x7f", "a\u0085", "a\xff"} {
		if validate(paths[:1], sql) == nil {
			t.Fatalf("accepted invalid SQL bytes (%d)", len(sql))
		}
	}
	for _, files := range [][]string{nil, append(paths, paths[0]), {"素材/../x.csv"}, {"素材/a.txt"},
		{"素材/aux.csv"}, {"素材/a.csv", "素材/数据.xlsx"}, {"素材/a.parquet/"}} {
		if validate(files, "SELECT * FROM 表") == nil {
			t.Fatal(files)
		}
	}
}
