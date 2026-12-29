package station

import (
	"slices"
	"strings"
	"testing"
	"wscompute/proto"
)

func TestToolPinsAndPackageLayers(t *testing.T) {
	if len(fixedTools) != 13 {
		t.Fatal(len(fixedTools))
	}
	seen := map[string]bool{}
	for _, p := range fixedTools {
		q := proto.PutReq{Tool: p.ID, Path: p.File, Size: p.Size, Sha256: p.SHA256}
		if seen[p.ID] || !p.Matches(q) || len(p.ArchiveSHA256) != 64 || len(p.SHA256) != 64 || p.ArchiveSize <= 0 {
			t.Fatal(p)
		}
		seen[p.ID] = true
		q.Sha256 = p.ArchiveSHA256
		if p.ArchiveSHA256 != p.SHA256 && p.Matches(q) {
			t.Fatal("package used as member")
		}
	}
	for task, tools := range taskTools {
		if len(ToolPlan(task, false)) != len(tools) || len(ToolPlan(task, true)) != len(tools) {
			t.Fatal(task)
		}
	}
	a, b := ToolPlan("语音转文字", false), ToolPlan("语音转文字", true)
	if len(a) != 3 || a[1].ID == b[1].ID || !strings.Contains(b[1].ID, "avx2") {
		t.Fatal(a, b)
	}
	if got := MissingTools("语音转文字", true, map[string]string{a[0].ID: a[0].SHA256}); len(got) != 2 {
		t.Fatal(got)
	}
	p := ToolPin{Size: 3, SHA256: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}
	if !p.Verify(strings.NewReader("abc"), false) || p.Verify(strings.NewReader("abcx"), false) || p.Verify(strings.NewReader("abc"), true) {
		t.Fatal("verification")
	}
}
func TestMediaValidation(t *testing.T) {
	for s, n := range map[string]int64{"0": 0, "0.1": 100, "01": -1, "1.0000": -1, "86399.999": 86399999, "86400": -1, "1.": -1, ".2": -1, "0.001": 1} {
		if Milliseconds(s) != n {
			t.Fatal(s)
		}
	}
	cuts, e := SplitCutFrames([]string{"0.001", "3.125", "8"})
	if e != nil || !slices.Equal(cuts, []int64{48, 150000, 384000}) {
		t.Fatal(cuts, e)
	}
	pages, e := PDFImagePages("3,1-2,6-4")
	if e != nil || !slices.Equal(pages, []int{3, 1, 2, 6, 5, 4}) {
		t.Fatal(pages, e)
	}
	if _, e := PDFImagePages("1-21"); e == nil {
		t.Fatal("page limit")
	}
	good := "源视频,起点,时长\n素材/样例.mp4,0.001,0.034\n"
	if edits, e := ParseEditList([]byte(good)); e != nil || edits[0].LengthMS != 34 {
		t.Fatal(edits, e)
	}
	if _, e := ParseEditList([]byte(strings.Replace(good, "034", "033", 1))); e == nil {
		t.Fatal("duration")
	}
}
func TestExternalTaskShapes(t *testing.T) {
	v, a, p, s, m, i := "素材/a.mp4", "素材/a.wav", "素材/a.pdf", "素材/a.srt", "项目/a.md", "素材/a.png"
	all := map[string][]string{
		"工具自检": {}, "视频信息": {v}, "视频抽帧": {v, "0"}, "视频截取": {v, "1", "600"}, "视频转码": {v}, "视频预览": {v},
		"视频缩略图": {v}, "提取音频": {v}, "视频拼接": {v, v}, "按剪辑单渲染": {"项目/清单.csv"},
		"字幕直显": {v, s}, "加字幕": {v, s, "zho"}, "响度统一": {a}, "音频切分": {a, "1"}, "语音转文字": {a, "auto"},
		"图片放大": {i}, "OCR文字识别": {i}, "文档转Word": {m}, "文档转PDF": {m}, "PDF合并": {p, p}, "PDF拆分": {p, "3,1"}, "PDF转图片": {p, "1-2"},
	}
	if len(all) != 22 {
		t.Fatal(len(all))
	}
	for name, args := range all {
		q := TaskRequest{Task: name, Args: args}
		if q.Validate() != nil || len(ToolPlan(name, false)) == 0 {
			t.Fatal(name)
		}
		q.Args = []string{"../invalid"}
		if q.Validate() == nil {
			t.Fatal(name)
		}
	}
}
