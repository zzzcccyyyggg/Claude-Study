package wxbridge

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func groupDiagLine(text string, x, y, h int) OCRLine {
	return OCRLine{Text: text, X0: x, Y0: y, X1: x + 96, Y1: y + h}
}

func TestGroupDiagTitleReread(t *testing.T) {
	first, second := "资料页", "测试群（３）"
	sample := &GroupReadSample{Title: "其他(5)", Initial: &first, Reread: &second}
	q := GroupDiagRequest{Group: "测试群", Read: sample}
	r, e := DiagnoseGroup(q)
	if e != nil || !r.ManualSelection || !r.Sparse || !r.Read.TitleOK || r.Read.TitleMatchesGroup || !r.Read.TitleHasCount || *r.Read.MemberCount != 5 {
		t.Fatalf("the three title readings must be independent: %+v %v", r, e)
	}
	sample.Initial = nil
	sample.Reread = nil
	for _, p := range []struct {
		title   string
		count   int
		matched bool
	}{
		{"测试群", -1, false}, {"测试群[0)", 0, true}, {"? (4)\n测试群（٢٤）", 24, true},
		{"试验群 (9)", 9, false}, {"测试组 (9)", 9, true}, {"测试群(99999)", -1, false}, {"测试群 (3)(6)", 6, false},
	} {
		sample.Title = p.title
		r, e = DiagnoseGroup(q)
		if e != nil || r.Read.TitleOK != p.matched || r.Read.TitleMatchesGroup != p.matched || r.ManualSelection == p.matched ||
			r.Read.TitleHasCount != (p.count >= 0) || (p.count >= 0 && *r.Read.MemberCount != p.count) {
			t.Fatalf("%q: %+v %v", p.title, r, e)
		}
	}
}

func TestGroupDiagLabelCensus(t *testing.T) {
	q := GroupDiagRequest{Group: "试验", Read: &GroupReadSample{
		Title: "试验(7)", Names: " 甲乙， 甲乙;Alpha、\n丙 ；",
		Lines: []OCRLine{
			groupDiagLine(" 甲乙 ", 52, 10, 12), groupDiagLine("甲二", 53, 44, 12), groupDiagLine("甲乙正文", 48, 80, 20),
			groupDiagLine("Ａlpha ?", 50, 103, 20), groupDiagLine("Alpha(4)", 50, 129, 18), groupDiagLine("正文", 50, 150, 22),
		},
		Bubbles:   []Bubble{{Text: "  甲乙\n正文"}, {Text: "ALPHA"}, {Text: "后文"}},
		Duplicate: "甲乙", After: []OCRLine{{Text: "甲乙"}, {Text: "甲二"}}, Remark: "群昵称", Seconds: 2.675}}
	r, e := DiagnoseGroup(q)
	if e != nil {
		t.Fatal(e)
	}
	if r.Sparse || len(r.Read.Labels) != 4 || r.Read.OCRSeconds != 2.67 || len(r.Rows) != 7 ||
		*r.Read.DuplicateName != (GroupDuplicate{Hits: 2, Before: 4}) {
		t.Fatal(r)
	}
	for _, k := range []string{"成员1", "成员2"} {
		s := r.Read.Labels[k]
		if s.Hits != 2 || s.Exact != 1 || s.Merged != 1 || !s.BubbleStartsWithIt || *s.XOffset != 4 || *s.HeightRatio != 0.63 {
			t.Fatal(k, s)
		}
	}
	if s := r.Read.Labels["成员3"]; s.Hits != 1 || s.Exact != 0 || s.Merged != 1 || !s.BubbleStartsWithIt {
		t.Fatal(s)
	}
	if s := r.Read.Labels["成员4"]; s.Hits != 0 || s.HeightRatio != nil || s.XOffset != nil {
		t.Fatal(s)
	}
}

func TestGroupDiagCopyRetry(t *testing.T) {
	lines := []OCRLine{groupDiagLine("甲", 38, 10, 12), groupDiagLine("@助手 提问", 44, 40, 16), groupDiagLine("第二行", 43, 60, 17)}
	original := slices.Clone(lines)
	retry := "@助手\u2005\u001c答复"
	empty := ""
	b := GroupDiagBubble{Bubble: Bubble{Side: "L", Text: "甲\n@助手 提问\n第二行", Lines: lines}}
	a := &GroupAtSample{Self: "助手", Bubbles: []GroupDiagBubble{{Bubble: Bubble{Text: "@助手"}}, b}, Retry: &retry}
	q := GroupDiagRequest{Group: "试验", At: a}
	r, e := DiagnoseGroup(q)
	if e != nil || !r.At.FoundBubble || !r.At.Copied || *r.At.CopyAnchor != "last" || !r.At.OCRHasSeparator ||
		!r.At.OCRStartsWithAt || r.At.BubbleLines != 2 || !r.At.CopyForm.Found ||
		!slices.Equal(r.At.CopyForm.Separator, []int{8197, 28}) ||
		!slices.Equal(r.At.CopyShape, []string{"L", "L", "S:8197", "S:28", "L", "L"}) ||
		!slices.Equal(r.CopyAttempts, [][2]int{{84, 48}, {83, 68}}) {
		t.Fatalf("%+v %v", r, e)
	}
	a.Copied = &empty
	r, e = DiagnoseGroup(q)
	if e != nil || !r.At.Copied || len(r.CopyAttempts) != 1 || *r.At.CopyAnchor != "first" || r.At.CopyForm.Found {
		t.Fatal(r, e)
	}
	a.Copied = nil
	a.Bubbles[1].Lines = lines[:2]
	r, e = DiagnoseGroup(q)
	if e != nil || r.At.Copied || len(r.CopyAttempts) != 1 || r.At.CopyAnchor != nil || r.At.BubbleLines != 1 {
		t.Fatal(r, e)
	}
	a.Bubbles = []GroupDiagBubble{{Bubble: Bubble{Side: "L", Text: "@助手", Lines: lines[:1]}, LabelOnly: true}}
	r, e = DiagnoseGroup(q)
	if e != nil || r.At.FoundBubble || r.At.GroupCopyReport != nil || !reflect.DeepEqual(lines, original) {
		t.Fatal(r, e)
	}
}

func TestGroupDiagBadge(t *testing.T) {
	a := &GroupAtSample{Self: "助", Manual: true, Muted: "是", Origin: [2]int{10, 70}, List: []OCRLine{
		groupDiagLine("试验 昨天", 40, 100, 10), groupDiagLine("You were mentioned [draft]", 40, 90, 10),
		groupDiagLine("3 条新消息 muted", 40, 140, 10), groupDiagLine("新消息", 40, 141, 10),
	}}
	for i := 0; i < 11; i++ {
		a.Pixels = append(a.Pixels, GroupBadgePixel{10 + i, 90, 201, 129, 129})
	}
	a.Pixels = append(a.Pixels, GroupBadgePixel{38, 90, 255, 0, 0}, GroupBadgePixel{21, 130, 255, 0, 0},
		GroupBadgePixel{21, 90, 200, 0, 0}, GroupBadgePixel{22, 90, 201, 130, 0}, GroupBadgePixel{23, 90, 255, 0, 130})
	q := GroupDiagRequest{Group: "试验", At: a}
	for _, n := range []int{11, 12} {
		r, e := DiagnoseGroup(q)
		if e != nil || !r.At.ListRowFound || r.At.SwitchedBy != "manual" || *r.At.RedBadgePixels != n ||
			!slices.Equal(r.At.ListWords, []string{"有人@我", "草稿", "条", "免打扰", "["}) ||
			strings.Contains(r.Verdicts["at"], "✓ 这个群那一行有红点") != (n == 12) {
			t.Fatal(r, e)
		}
		a.Pixels = append(a.Pixels, GroupBadgePixel{37, 129, 255, 0, 0})
	}
	if _, e := DiagnoseGroup(q); e != errSample {
		t.Fatal("duplicate coordinates counted as separate pixels")
	}
}

func TestGroupDiagCardSendAndPrivacy(t *testing.T) {
	id := "secret_code-007"
	name := "SyntheticName"
	copied := "@" + name + " private-message"
	q := GroupDiagRequest{Group: "SyntheticGroup", Read: &GroupReadSample{Names: name, Title: "SyntheticGroup(3)", Lines: []OCRLine{{Text: name}}},
		At:   &GroupAtSample{Self: name, Copied: &copied, Bubbles: []GroupDiagBubble{{Bubble: Bubble{Text: copied}}}},
		Card: &GroupCardSample{Known: id, Bubbles: []Bubble{{Side: "L"}, {Side: "L", X0: 80, Y0: 30}, {Side: "R"}}, Left: 45},
		Send: &GroupSendSample{Who: name, Confirm: "Y", Changed: true, Real: "普通"}}
	for _, c := range []struct{ line, want string }{{"WeChat ID：secret_code-008", "one-off"}, {"其他：secret_code-007X", "none"},
		{"微信号：SECRET_code-008，secret_ code-007", "exact"}} {
		q.Card.Lines = []OCRLine{{Text: c.line}}
		r, e := DiagnoseGroup(q)
		if e != nil || *r.Card.WXIDReadable != c.want || *r.CardAnchor != [2]int{53, 44} || *r.Send.RealMention != "普通" || !r.Send.ConfirmedOnScreen {
			t.Fatal(r, e)
		}
		raw, e := json.Marshal(r)
		if e != nil {
			t.Fatal(e)
		}
		for _, text := range []string{id, name, q.Group, "private-message", "secret_code"} {
			if strings.Contains(string(raw), text) {
				t.Fatal("private input echoed")
			}
		}
	}
	q.Send.Confirm = "n"
	if _, e := DiagnoseGroup(q); e != errSample {
		t.Fatal("send without confirmation")
	}
	q.Send = nil
	q.Card.Bubbles = q.Card.Bubbles[2:]
	if _, e := DiagnoseGroup(q); e != errSample {
		t.Fatal("missing incoming bubble")
	}
}

func TestGroupDiagBounds(t *testing.T) {
	for _, q := range []GroupDiagRequest{
		{}, {Group: "试验"}, {Read: &GroupReadSample{}},
		{Group: "试验", Read: &GroupReadSample{Names: strings.Repeat("甲,", 65)}},
		{Group: "试验", Read: &GroupReadSample{Seconds: -1}},
		{Group: "试验", At: &GroupAtSample{Self: strings.Repeat("a", 257)}},
		{Group: "试验", At: &GroupAtSample{List: make([]OCRLine, 1025)}},
		{Group: "试验", At: &GroupAtSample{List: []OCRLine{{Y0: 2, Y1: 1}}}},
		{Group: "试验", Send: &GroupSendSample{Confirm: "y"}},
	} {
		if _, e := DiagnoseGroup(q); e != errSample {
			t.Fatal("accepted invalid request")
		}
	}
}
