package wxbridge

import (
	"image"
	"image/color"
	"slices"
	"strings"
	"testing"
)

func TestBridgeNameTextAndScores(t *testing.T) {
	raw := " \x1cＡ　Ｂ \r\u200b\n　中\u2060 \r\n"
	if NormalizeText(raw) != "Ａ　Ｂ\n\n　中" || ComparisonText(raw) != "ab中" {
		t.Fatal("source and comparison text confused")
	}
	for _, c := range []struct {
		a, b     string
		d        int
		sim, acc float64
	}{
		{"", "", 0, 1, 1}, {"", "a", 1, 0, 0}, {"a", "", 1, 0, 0},
		{"ﬃＣＥ", "ffice", 0, 1, 1}, {"A\u200b\u030a", "Å", 0, 1, 1},
		{"字甲乙丙", "字甲", 2, .5, 0}, {"字甲", "字甲乙丙", 2, .5, .5},
		{"甲乙丙丁", "甲子丙丁", 1, .75, .75},
		{strings.Repeat("甲", 128), strings.Repeat("乙", 64) + strings.Repeat("甲", 64), 64, .5, .5},
	} {
		r, ok := MeasureOCR(c.a, c.b)
		if !ok || r != (OCRConfidence{c.d, c.sim, c.acc}) {
			t.Fatal("OCR measurement", r, ok)
		}
	}
	for _, oversized := range []string{strings.Repeat("甲", 4097), strings.Repeat(" ", 65537), "\xff"} {
		if _, ok := MeasureOCR(oversized, ""); ok {
			t.Fatal("unbounded OCR measurement")
		}
	}
	if !NameHint("Me", "Ajoker") || !NameHint("主控", "测试王控") || NameHint("", "甲乙") ||
		NameHint("甲", "乙") || NameHint("主控", "控") || NameHint("abc", strings.Repeat("x", 1025)) {
		t.Fatal("sliding window diagnostic")
	}
	if testBridge(t).Handle(epoch, Event{Title: "Ajoker", Side: "L", Text: "提问"}).Action != "drop" {
		t.Fatal("diagnostic guess used as a recipient")
	}
}

func TestBridgeNamePiecesAndGroupCounts(t *testing.T) {
	if got := titlePieces("？\n甲\n甲\n乙"); !slices.Equal(got, []string{"甲", "甲", "乙", "甲甲乙"}) {
		t.Fatal(got)
	}
	for _, c := range []struct {
		title, group string
		n            int
	}{
		{"?\n群名（\x1e٠０３ ]\n乙(4)", "群名", 3}, {"群名(０)", "群名", 0},
		{"群名[𝟘𝟙𝟚𝟛）", "群名", 123}, {" (22) \n乙[４]", "乙", 4},
	} {
		group, n := diagSplitTitle(c.title)
		if group != c.group || n == nil || *n != c.n {
			t.Fatal(c, n)
		}
	}
	for _, bad := range []string{"群名(2)(3)", "群名", "群名(12345)", "群名⑵", "？(3)"} {
		if diagTitleOK("群名", bad) {
			t.Fatal("bad group count", bad)
		}
	}
	if titleLabel("甲 昨天 星期三 １２:２３") != "甲 昨天" ||
		titleLabel("甲 １１/２３ FRİ") != "甲" || titleLabel("甲 １１：２３") != "甲 １１：２３" {
		t.Fatal("remove at most two time suffixes before width normalization")
	}
	if !nearName("甲乙丙丁戊己", "甲乙丙丁子丑") || nearName("甲乙丙丁戊", "甲乙丙子丑") ||
		nearName("alpha", "alpba") || !nearName("éa", "éb") {
		t.Fatal("non-ASCII threshold")
	}
}

func TestBridgeNameCandidateAndSelected(t *testing.T) {
	b, err := New(Config{Contacts: []Contact{{Name: "file"}, {Name: "Café"}, {Name: "主控"}, {Name: "主机"}},
		Groups: []Group{{Name: "工作组", Self: "助手", Members: []string{"Ωﬃce", "😑小王"}}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ title, want string }{
		{"？\nﬁ\nＬｅ", "file"}, {"Cafe\u0301 １２:３４ 昨天", "Café"}, {"主机\n主控", "主控"},
		{"主人", ""}, {"主控\n其他组[٠٢]", ""}, {"主控(３)", ""}, {"工作组(1)(2)", ""},
		{"file\n工作组（١）", "工作组"}, {"工作组", ""}, {strings.Repeat(" ", 1024) + "file", ""},
	} {
		e := Event{Title: c.title, Side: "L", Sender: "Ωffice", Text: "@助手 内容"}
		r := b.Handle(epoch, e)
		if c.want == "" && r.Action != "drop" || c.want != "" && (r.Action != "forward" || r.Peer != c.want) {
			t.Fatal(c, r)
		}
		if s := b.HandleSelected(epoch, e); s.Action != "drop" {
			t.Fatal("selected chat accepted OCR", s)
		}
	}
	e := Event{Title: "工作组(2)", Side: "L", Text: "@助手 内容"}
	for _, sender := range []string{"小王", "😑小玉", "Ωff1ce", ""} {
		e.Sender = sender
		if r := b.Handle(epoch, e); r.Reason != "not-member" {
			t.Fatal(r)
		}
	}
	e.Sender = "Ωffice"
	if b.HandleSelected(epoch, e).Action != "drop" {
		t.Fatal("selected sender changed")
	}
	e.Sender = "Ωﬃce"
	if b.HandleSelected(epoch, e).Action != "forward" {
		t.Fatal("exact sender failed")
	}
	screen := []Event{{Side: "L", Text: "第一条"}}
	if how, _ := b.Observe(epoch, "ﬁle", screen); how != "first" {
		t.Fatal(how)
	}
	screen = append(screen, Event{Side: "L", Text: "第二条"})
	if _, rs := b.Observe(epoch, "file", screen); len(rs) != 1 || rs[0].Peer != "file" || rs[0].Action != "forward" {
		t.Fatal(rs)
	}
	if how, _ := b.ObserveSelected(epoch, "ﬁle", screen, false); how != "unknown-peer" {
		t.Fatal(how)
	}
}

func TestBridgeNameUnreadAndLegacy(t *testing.T) {
	b, err := New(Config{Contacts: []Contact{{Name: "file"}}, Groups: []Group{{Name: "Team", Self: "助手", Members: []string{"甲"}}}})
	if err != nil {
		t.Fatal(err)
	}
	im := image.NewRGBA(image.Rect(10, 20, 320, 380))
	paintPanel(im, image.Rect(25, 70, 37, 71), color.RGBA{250, 81, 81, 255})
	lines := []OCRLine{{95, 70, 176, 90, "ﬁle １２:０１", .84}, {95, 170, 210, 190, "Team[٣] 昨天", .92},
		{95, 194, 230, 214, "[有人＠我]", 1}}
	if names, e := b.UnreadChats(im, lines); e != nil || !slices.Equal(names, []string{"file", "Team"}) {
		t.Fatal(names, e)
	}
	if names, e := b.UnreadChatsLegacy(im, lines); e != nil || len(names) != 0 {
		t.Fatal(names, e)
	}
	if indices := GroupRows("Team", lines); !slices.Equal(indices, []int{1}) {
		t.Fatal(indices)
	}
	lines[0].Text = "file(٤)"
	lines[2].Text = "普通预览"
	if names, e := b.UnreadChats(im, lines); e != nil || len(names) != 0 {
		t.Fatal(names, e)
	}
}

func TestBridgeNameCollisions(t *testing.T) {
	b, err := New(Config{Contacts: []Contact{{Name: "file"}, {Name: "ﬁle"}},
		Groups: []Group{{Name: "Office", Self: "助手", Members: []string{"甲"}},
			{Name: "Oﬃce", Self: "助手", Members: []string{"甲"}}, {Name: "项目", Self: "助手", Members: []string{"file", "ﬁle"}}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"file", "ﬁle", "Office(3)", "Oﬃce(3)", "项目(3)"} {
		e := Event{Title: title, Side: "L", Sender: "file", Text: "@助手 内容"}
		if title == "Office(3)" || title == "Oﬃce(3)" {
			e.Sender = "甲"
		}
		if r := b.Handle(epoch, e); r.Action != "drop" {
			t.Fatal("ambiguous", r)
		}
		if r := b.HandleSelected(epoch, e); r.Action != "forward" {
			t.Fatal("exact legacy identity lost", r)
		}
	}
	img := image.NewRGBA(image.Rect(10, 20, 320, 380))
	if names, e := b.UnreadChats(img, []OCRLine{{95, 70, 176, 90, "Office", 1}, {95, 95, 198, 115, "mentioned", 1}}); e != nil || len(names) != 0 {
		t.Fatal(names, e)
	}
}
