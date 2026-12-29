package wxbridge

import (
	"encoding/json"
	"image"
	"image/color"
	"slices"
	"strings"
	"testing"
)

func TestChatSelectionAndTitle(t *testing.T) {
	b := testBridge(t)
	l := DefaultLayout()
	window := image.Rect(10, 40, 1010, 840)
	main := ChatWindow{Visible: true, Client: true, Bounds: window, Name: " WeIXin ", Title: "主控", Words: []string{"登录"}}
	other := ChatWindow{Visible: true, Client: true, Bounds: image.Rect(0, 0, 1600, 950), Name: "搜索"}
	tiny := main
	tiny.Bounds = image.Rect(0, 0, 50, 290)
	hidden, foreign := main, main
	hidden.Visible = false
	foreign.Client = false
	if i, s := b.CheckChatWindow([]ChatWindow{hidden, foreign, tiny}, l, "主控"); i != -1 || s != "no-window" {
		t.Fatal(i, s)
	}
	if i, s := b.CheckChatWindow([]ChatWindow{other, main, main}, l, "主控"); i != 1 || s != "ready" {
		t.Fatal(i, s)
	}
	if i, s := b.CheckChatWindow([]ChatWindow{other, other}, l, "主控"); i != 0 || s != "needs-calibration" {
		t.Fatal(i, s)
	}
	other.Words = []string{"QR", "CODE"}
	if _, s := b.CheckChatWindow([]ChatWindow{other}, l, "主控"); s != "logged-out" {
		t.Fatal(s)
	}
	main.Title = "项目组(3)"
	if _, s := b.CheckChatWindow([]ChatWindow{main}, l, "项目组"); s != "ready" {
		t.Fatal(s)
	}
	if _, s := b.CheckChatWindow([]ChatWindow{main}, l, "主控"); s != "other-chat" {
		t.Fatal(s)
	}
	main.Words = nil
	for _, title := range []string{"主机", "主控（2）", "项目组", "主控\nMe"} {
		main.Title = title
		if _, s := b.CheckChatWindow([]ChatWindow{main}, l, "主控"); s != "other-chat" {
			t.Fatal(title, s)
		}
	}
	if box, err := l.ListRegion(window); err != nil || box != image.Rect(66, 112, 330, 836) {
		t.Fatal(box, err)
	}
	if box, err := l.InputRegion(window); err != nil || box != image.Rect(334, 698, 980, 840) {
		t.Fatal(box, err)
	}
	if _, err := l.ListRegion(tiny.Bounds); err == nil {
		t.Fatal("invalid list")
	}
	if _, err := l.InputRegion(tiny.Bounds); err == nil {
		t.Fatal("invalid input")
	}
}

func TestChatUnread(t *testing.T) {
	b := testBridge(t)
	im := image.NewRGBA(image.Rect(53, 80, 309, 490))
	paintPanel(im, im.Bounds(), panelBG)
	lines := []OCRLine{
		{141, 260, 241, 280, "主控 09:34", .96}, {141, 110, 166, 130, "Me", 1},
		{141, 331, 243, 352, "项目组(13)", 1}, {142, 355, 239, 376, "[有人＠我]", 1},
		{141, 410, 200, 429, "主控", 1},
	}
	red := color.RGBA{250, 81, 81, 255}
	paintPanel(im, image.Rect(68, 111, 79, 112), red)
	paintPanel(im, image.Rect(108, 260, 112, 263), red)
	paintPanel(im, image.Rect(90, 418, 120, 422), red)
	items, e := b.UnreadChats(im, lines)
	if e != nil || !slices.Equal(items, []string{"主控", "项目组"}) {
		t.Fatal(items, e)
	}
	im.Set(79, 111, red)
	items, e = b.UnreadChats(im, lines)
	if e != nil || !slices.Equal(items, []string{"Me", "主控", "项目组"}) {
		t.Fatal(items, e)
	}
	lines[3].Text = "普通群消息"
	paintPanel(im, image.Rect(105, 338, 118, 342), red)
	items, e = b.UnreadChats(im, lines)
	if e != nil || !slices.Equal(items, []string{"Me", "主控"}) {
		t.Fatal(items, e)
	}
	lines[3].Text = "YOU WERE MENTIONED"
	items, e = b.UnreadChats(im, lines)
	if e != nil || len(items) != 3 || items[2] != "项目组" {
		t.Fatal(items, e)
	}
	if _, e = b.UnreadChats(nil, nil); e == nil {
		t.Fatal("missing panel")
	}
	lines[0].X0 = 0
	if _, e = b.UnreadChats(im, lines); e == nil {
		t.Fatal("out of bounds")
	}
	hints := []OCRLine{{Y0: 45, Text: "项目组(33)"}, {Y0: 10, Text: "项目组 11:22"}, {Y0: 6, Text: "项目组"}, {Y0: 19, Text: "项目组（6）"}, {Y0: 5, Text: "不相关"}}
	if got := GroupRows("项目组", hints); !slices.Equal(got, []int{2, 1, 3}) {
		t.Fatal(got)
	}
}

func TestChatProbeExcludesContent(t *testing.T) {
	im := image.NewGray(image.Rect(20, 30, 300, 240))
	paintPanel(im, image.Rect(70, 30, 300, 240), color.Gray{100})
	paintPanel(im, image.Rect(20, 155, 300, 240), color.Gray{200})
	in := []OCRLine{{30, 45, 69, 67, "ＳＥＡＲＣＨ", .96}, {89, 67, 199, 86, " 私人内容 ", .97}, {113, 150, 220, 170, "Search", .9}}
	p, err := ProbeChat(im, in)
	if err != nil || p.Width != 280 || p.Height != 210 || p.Lines[1].Chars != 4 || p.Lines[1].Word != "" {
		t.Fatal(p, err)
	}
	if !slices.Equal(p.Anchors["search"], []ChatBox{{10, 15, 39, 22}, {93, 120, 107, 20}}) {
		t.Fatal(p)
	}
	if len(p.Vertical) != 1 || p.Vertical[0] != (ChatEdge{49, 60}) || len(p.Horizontal) != 1 || p.Horizontal[0] != (ChatEdge{124, 118}) {
		t.Fatal(p)
	}
	raw, e := json.Marshal(p)
	if e != nil || strings.Contains(string(raw), "私人内容") {
		t.Fatal(string(raw), e)
	}
	if _, e := ProbeChat(nil, nil); e == nil {
		t.Fatal("missing panel")
	}
	if _, e := ProbeChat(im, []OCRLine{{}}); e == nil {
		t.Fatal("bad OCR input")
	}
}

func TestChatChangeAndPaste(t *testing.T) {
	var absent *ChatSnapshot
	empty := &ChatSnapshot{}
	delta := &ChatSnapshot{}
	if absent.Changed(nil, false) || !empty.Changed(nil, false) {
		t.Fatal("nil comparison")
	}
	for i := range 74 {
		delta.grid[i] = 25
	}
	delta.grid[0] = 24
	if empty.Changed(delta, false) {
		t.Fatal("below 0.3%")
	}
	delta.grid[0] = 25
	if !empty.Changed(delta, false) || empty.Changed(delta, true) {
		t.Fatal("different input threshold")
	}
	for i := range 245 {
		delta.grid[i] = 255
	}
	if empty.Changed(delta, true) {
		t.Fatal("below 1%")
	}
	delta.grid[245] = 255
	if !empty.Changed(delta, true) {
		t.Fatal("over 1%")
	}
	full := image.NewRGBA(image.Rect(0, 0, 98, 182))
	paintPanel(full, full.Bounds(), color.White)
	s, err := NewChatSnapshot(full)
	if err != nil || s.grid[0] != 255 || s.grid[len(s.grid)-1] != 255 {
		t.Fatal(err)
	}
	if _, err := NewChatSnapshot(nil); err == nil {
		t.Fatal("empty snapshot")
	}
	series := []*ChatSnapshot{delta, empty, delta}
	if v := ChatPaste(empty, series); v != "pending" {
		t.Fatal(v)
	}
	if v := ChatPaste(empty, append(series, delta)); v != "pasted" {
		t.Fatal(v)
	}
	if v := ChatPaste(empty, []*ChatSnapshot{nil}); v != "invalid" {
		t.Fatal(v)
	}
	if v := ChatPaste(nil, nil); v != "invalid" {
		t.Fatal(v)
	}
	fail := slices.Repeat([]*ChatSnapshot{empty}, 30)
	if v := ChatPaste(empty, fail); v != "not-pasted" {
		t.Fatal(v)
	}
	fail[29] = s
	if v := ChatPaste(empty, fail); v != "pasted" {
		t.Fatal(v)
	}
}
