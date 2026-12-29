package wxbridge

import (
	"image"
	"math"
	"slices"
	"strings"
	"testing"
)

func TestChatWindowRegions(t *testing.T) {
	c := DefaultLayout()
	window := image.Rect(10, 40, 1010, 840)
	title, body, err := c.Regions(window)
	if err != nil || title != image.Rect(80, 71, 600, 111) || body != image.Rect(334, 124, 980, 694) {
		t.Fatal(title, body, err)
	}
	names := []OCRLine{
		{420, 80, 430, 95, "?", .4}, {299, 80, 326, 95, "搜索", 1}, {314, 82, 381, 96, "主控", 1},
	}
	ocr := []OCRLine{{389, 152, 467, 168, "测试", .97}}
	before := slices.Clone(names)
	im := image.NewGray(window)
	name, items, e := ReadChat(im, c, names, ocr, false)
	if e != nil || name != "主控\n?" || len(items) != 1 || items[0].Text != "测试" || !slices.Equal(names, before) {
		t.Fatal(name, items, e)
	}
	for _, change := range []func(*ChatLayout){
		func(l *ChatLayout) { l.Size.X-- },
		func(l *ChatLayout) { l.Title.Y = l.MsgTL.Y },
		func(l *ChatLayout) { l.Title.X = l.MsgTL.X - 151 },
		func(l *ChatLayout) { l.Input.Y = l.MsgBR.Y },
		func(l *ChatLayout) { l.Search.X = l.MsgTL.X },
		func(l *ChatLayout) { l.MsgTL.X = l.MsgBR.X },
		func(l *ChatLayout) { l.MsgBR.Y = l.Size.Y },
		func(l *ChatLayout) { l.Search.X = -1 },
	} {
		bad := c
		change(&bad)
		if _, _, e := ReadChat(im, bad, names, ocr, false); e == nil {
			t.Fatal(bad)
		}
	}
	if _, _, e := ReadChat(nil, c, names, ocr, false); e == nil {
		t.Fatal("empty window")
	}
	if _, _, e := ReadChat(im, c, ocr, ocr, false); e == nil {
		t.Fatal("wrong title area")
	}
	if _, _, e := ReadChat(im, c, names, names, false); e == nil {
		t.Fatal("wrong body area")
	}
}

func TestChatBoundsAndInput(t *testing.T) {
	for _, r := range []image.Rectangle{{}, image.Rect(0, 0, 8193, 1), image.Rect(0, 0, 4096, 4096), image.Rect(-1<<30, 0, 1<<30, 3)} {
		if _, e := TextBubbles(r, nil, false); e == nil {
			t.Fatal(r)
		}
	}
	if _, e := ReadBubbles(nil, nil, false); e == nil {
		t.Fatal("missing image")
	}
	box := image.Rect(-20, -20, 80, 80)
	for _, rows := range [][]OCRLine{
		{{0, -22, 10, 10, "bad", .99}}, {{0, 0, 0, 1, "bad", .99}}, {{7, 0, 1, 1, "bad", .99}},
		{{0, 0, 10, 10, "bad", math.NaN()}}, {{0, 0, 10, 10, "bad", 1.1}}, {{0, 0, 10, 10, "bad", -.1}},
		{{0, 0, 10, 10, "\xff", 1}}, {{0, 0, 10, 10, strings.Repeat("a", 128<<10), 1}, {0, 0, 10, 10, "b", 1}},
		make([]OCRLine, 513),
	} {
		if _, e := ReadBubbles(image.NewGray(box), rows, false); e == nil {
			t.Fatal("bad lines accepted")
		}
	}
	v, e := TextBubbles(box, []OCRLine{{-19, -17, -8, -10, "一", .4995}, {1, 1, 6, 6, "二", .4996}}, false)
	if e != nil || len(v) != 1 || v[0].Text != "二" || v[0].Lines[0].Score != .5 {
		t.Fatal(v, e)
	}
	if threePlaces(.0625) != .062 || threePlaces(.1875) != .188 || threePlaces(.0005) != .001 {
		t.Fatal("score rounding")
	}
}
