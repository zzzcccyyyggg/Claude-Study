package wxbridge

import (
	"image"
	"image/color"
	"image/draw"
	"slices"
	"testing"
)

func TestBubbleRows(t *testing.T) {
	lines := []OCRLine{
		{72, 12, 103, 28, "。", .12}, {10, 14, 68, 30, "正文甲", .97},
		{11, 36, 69, 52, "第二行", .75}, {195, 88, 245, 107, "昨天 12:35", 1},
		{194, 136, 248, 148, "\t", .95}, {3, 122, 59, 138, "昨天 12:35", .98},
		{340, 179, 421, 193, "右侧", .98}, {233, 203, 271, 219, "低分", .49},
	}
	original := slices.Clone(lines)
	items, e := TextBubbles(image.Rect(0, 0, 440, 230), lines, false)
	if e != nil || len(items) != 3 || !slices.Equal(lines, original) {
		t.Fatal(items, e)
	}
	a := items[0]
	if a.Text != "正文甲。\n第二行" || a.Lines[0].Score != .758 || a.Side != "L" || a.Anchor != [2]int{50, 21} || a.X1 != 103 || a.Y0 != 12 || a.Y1 != 52 {
		t.Fatal(a)
	}
	if items[1].Text != "昨天 12:35" || items[2].Side != "R" {
		t.Fatal(items)
	}
	for _, c := range []struct {
		gap, dy int
		text    string
	}{
		{8, 10, "甲乙"}, {9, 10, "甲 乙"}, {60, 9, "甲 乙"}, {61, 9, "甲"}, {4, 11, "甲"},
	} {
		a := OCRLine{5, 5, 45, 25, "甲", 1}
		b := OCRLine{45 + c.gap, 5 + c.dy, 66 + c.gap, 25 + c.dy, "乙", 1}
		joinLine(&a, b)
		if a.Text != c.text {
			t.Fatal(c, a)
		}
	}
	for _, v := range []string{"晚上 ２１：０５", "12:34:56", "１２月５日", "2025-02-18", "MONDAY", "Yesterday 1", "周日 10:31"} {
		l := OCRLine{60, 0, 90, 10, v, 1}
		if !isTimeMarker(image.Rect(0, 0, 150, 100), l) {
			t.Fatal(v)
		}
		l.X0, l.X1 = 78, 108
		if isTimeMarker(image.Rect(0, 0, 150, 100), l) {
			t.Fatal("12% boundary", v)
		}
	}
}

func paintPanel(im draw.Image, r image.Rectangle, c color.Color) {
	draw.Draw(im, r, image.NewUniform(c), image.Point{}, draw.Src)
}

var (
	lightGreen = color.RGBA{149, 236, 105, 255}
	darkGreen  = color.RGBA{62, 181, 117, 255}
	panelBG    = color.Gray{232}
)

func TestBubbleBackgroundColour(t *testing.T) {
	for _, green := range []color.RGBA{lightGreen, darkGreen} {
		im := image.NewRGBA(image.Rect(-20, 7, 580, 240))
		paintPanel(im, im.Bounds(), panelBG)
		paintPanel(im, image.Rect(62, 18, 520, 109), green)
		paintPanel(im, image.Rect(18, 148, 504, 195), color.White)
		lines := []OCRLine{
			{77, 24, 504, 48, "长回复", 1}, {79, 58, 136, 81, "短行", 1}, {306, 160, 440, 177, "靠右的白色", 1},
		}
		items, e := ReadBubbles(im, lines, false)
		if e != nil || len(items) != 2 || items[0].Side != "R" || items[0].Text != "长回复\n短行" || items[1].Side != "L" {
			t.Fatal(items, e)
		}
		if items[0].Event("主控").Side != "R" || items[1].Event("主控").OCR != "靠右的白色" {
			t.Fatal(items)
		}
	}
	for _, n := range []int{14, 15} {
		im := image.NewNRGBA(image.Rect(0, 0, 45, 35))
		for i := 0; i < n; i++ {
			im.Set(i%10, i/10, lightGreen)
		}
		lines := []OCRLine{{0, 0, 10, 10, "阈值", 1}, {43, 20, 44, 30, "回退", 1}}
		items, e := ReadBubbles(im, lines, false)
		if e != nil || len(items) != 2 || (items[0].Side == "R") != (n == 15) || items[1].Side != "R" {
			t.Fatal(n, items, e)
		}
	}
	if (shade{50, 90, 40}).green() || (shade{0, 90, 65}).green() {
		t.Fatal("strict channel thresholds")
	}
}

func TestBubbleGroupLabelAndReclassification(t *testing.T) {
	im := image.NewRGBA(image.Rect(0, 0, 340, 130))
	paintPanel(im, im.Bounds(), panelBG)
	paintPanel(im, image.Rect(6, 10, 56, 60), color.Gray{90})
	paintPanel(im, image.Rect(70, 12, 101, 26), color.Gray{120})
	paintPanel(im, image.Rect(69, 36, 209, 86), color.White)
	lines := []OCRLine{{70, 12, 101, 26, " 张三 ", 1}, {79, 42, 177, 61, "@助手 你好", 1}}
	raw, e := ReadBubbles(im, lines, false)
	if e != nil || len(raw) != 1 || !raw[0].Media || raw[0].Sender != "" {
		t.Fatal(raw, e)
	}
	items, e := ReadBubbles(im, lines, true)
	if e != nil || len(items) != 1 {
		t.Fatal(items, e)
	}
	b := items[0]
	if b.Side != "L" || b.Text != "@助手 你好" || b.Sender != "张三" || b.Media || b.Anchor != [2]int{119, 51} || b.Label == nil || *b.Label != [4]int{70, 12, 101, 26} || b.Block == nil || *b.Block != [4]int{69, 36, 209, 86} {
		t.Fatal(b)
	}
	ev := b.Event("项目组(3)")
	if ev.OCR != b.Text || ev.Copied != "" || ev.Text != "" || ev.ID != "" || ev.Sender != "张三" {
		t.Fatal(ev)
	}
	br := testBridge(t)
	if r := br.Handle(epoch, ev); r.Action == "forward" || r.Reason != "pending" {
		t.Fatal(r)
	}
	ev.Copied = ev.OCR
	if r := br.Handle(epoch, ev); r.Action != "forward" || r.Sender != "张三" {
		t.Fatal(r)
	}
	for _, indent := range []int{5, 6} {
		lines[1].X0 = 70 + indent
		lines[1].Y0 = 31
		parts, e := TextBubbles(im.Bounds(), lines, true)
		if e != nil || len(parts) != 1 || (parts[0].Sender != "") != (indent == 6) {
			t.Fatal(parts, e)
		}
	}
}

func TestBubbleMediaAndHash(t *testing.T) {
	im := image.NewRGBA(image.Rect(24, 30, 424, 360))
	paintPanel(im, im.Bounds(), panelBG)
	paintPanel(im, image.Rect(380, 40, 415, 75), color.Black)
	paintPanel(im, image.Rect(31, 161, 70, 200), color.Gray{99})
	for x := 0; x < 144; x++ {
		paintPanel(im, image.Rect(212+x, 42, 213+x, 140), color.Gray{uint8(10 + x)})
		paintPanel(im, image.Rect(87+x, 162, 88+x, 228), color.Gray{uint8(170 - x)})
	}
	paintPanel(im, image.Rect(107, 255, 247, 330), color.White)
	paintPanel(im, image.Rect(422, 30, 424, 360), color.Black)
	paintPanel(im, image.Rect(24, 247, 424, 248), color.Black)
	lines := []OCRLine{{230, 49, 274, 70, "图片", 1}, {263, 109, 322, 126, "说明", 1}}
	items, e := ReadBubbles(im, lines, false)
	if e != nil || len(items) != 2 {
		t.Fatal(items, e)
	}
	a, b := items[0], items[1]
	if a.Side != "R" || !a.Media || a.Text != "图片\n说明" || len(a.Lines) != 2 || *a.Block != [4]int{212, 42, 356, 140} {
		t.Fatal(a)
	}
	if b.Side != "L" || !b.Media || b.Text != "[图] 0000000000000000" || b.Anchor != [2]int{159, 195} {
		t.Fatal(b)
	}
	if v := testBridge(t).Handle(epoch, b.Event("主控")); v.Action == "forward" {
		t.Fatal(v)
	}
	empty, e := ReadBubbles(im, nil, false)
	if e != nil || len(empty) != 2 || empty[0].Text != "[图] ffffffffffffffff" {
		t.Fatal(empty, e)
	}
}

func TestBubbleFragmentLimit(t *testing.T) {
	flags := []bool{true, false, false, false, true, false, false, false, false, true}
	if got := spans(flags, 4); !slices.Equal(got, []span{{0, 5}, {9, 10}}) {
		t.Fatal(got)
	}
	im := image.NewGray(image.Rect(0, 0, 512, 512))
	for x := 8; x < 512; x += 6 {
		for y := 0; y < 512; y += 5 {
			im.SetGray(x, y, color.Gray{255})
		}
	}
	if _, e := ReadBubbles(im, nil, false); e == nil {
		t.Fatal("excessive blocks")
	}
}
