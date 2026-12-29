package station

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestStationRelAndRanges(t *testing.T) {
	for _, name := range []string{"../a", "a//b", "a/./b", "/a", "a/CON", "a/设备. ", "a/.result-123.tmp", "a/文件.传输中", "a:b", "a\\b", strings.Repeat("a/", 33), strings.Repeat("字", 86), strings.Repeat("abcdefgh/", 120)} {
		if _, err := CleanRel(name); err == nil {
			t.Errorf("allowed %q", name)
		}
	}
	for _, name := range []string{"", ".", "小组/报表.xlsx", "成果/", "项目/a"} {
		if _, err := CleanRel(name); err != nil {
			t.Error(err)
		}
	}
	for _, p := range []string{"", "素材", "项目", "成果", "工具箱"} {
		if !Protected(p) {
			t.Errorf("unprotected %s", p)
		}
	}
	for bits := 0; bits < 1024; bits++ {
		before := make([]bool, 10)
		for j := range before {
			before[j] = bits&(1<<j) != 0
		}
		after := make([]bool, len(before))
		if ExpandRanges(DoneRanges(before), after) != nil || !slices.Equal(before, after) {
			t.Fatal(bits)
		}
	}
	for _, r := range [][][2]int{{{-1, 0}}, {{2, 1}}, {{0, 2}, {2, 3}}, {{3, 4}}, {{3, 3}, {0, 0}}} {
		if ExpandRanges(r, make([]bool, 4)) == nil {
			t.Fatal(r)
		}
	}
	if FolderBlocks(0) != 0 || FolderBlocks(ChunkSize+1) != 2 || FolderChunk(ChunkSize+1, 1) != 1 || FolderChunk(1, -1) != 0 || FolderChunk(ChunkSize, 1) != 0 {
		t.Fatal("chunk bounds")
	}
	var m map[string]any
	b, _ := json.Marshal(Entry{Name: "空"})
	if json.Unmarshal(b, &m) != nil || m["size"] != nil {
		t.Error("zero size should be omitted")
	}
}
func TestStationStrictRequests(t *testing.T) {
	for _, v := range []string{"null", "[]", "{}{}", "{\"paht\":\"a\"}", "{\"path\":2}"} {
		if DecodeStrict([]byte(v), new(PathReq)) == nil {
			t.Error(v)
		}
	}
}
