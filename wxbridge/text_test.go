package wxbridge

import "testing"

func TestEmojiLabelsAppliedBeforeComparisonAndDelivery(t *testing.T) {
	b := testBridge(t)
	for _, label := range []string{"太阳", "汗", "裂开", "奋斗", "合十", "Bah！R", "ThumbsDown", "Pooh-pooh", "Speechless", "TearingUp"} {
		t.Run(label, func(t *testing.T) {
			e := Event{Title: "主控", Side: "L", OCR: "检查文件", Copied: "检查[" + label + "]文件"}
			if r := b.Handle(epoch, e); r.Action != "forward" || r.Body != "检查文件" {
				t.Fatal(r)
			}
			e.Notified, e.Copied = e.Copied, ""
			if r := b.Handle(epoch, e); r.Action != "forward" || r.Body != "检查文件" {
				t.Fatal(r)
			}
		})
	}
	if r := b.Handle(epoch, direct("[捂脸][ThumbsDown][OK] 保留 arr[0] [666] [WIP] [smile]")); r.Body != "[OK] 保留 arr[0] [666] [WIP] [smile]" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, direct("[裂开][ThumbsDown]")); r.Action != "drop" || r.Reason != "empty" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, direct("[红包]")); r.Action != "reply" {
		t.Fatal("standalone placeholder takes priority over label removal", r)
	}
}

func TestInlineQuoteClosingMarkNeedsAnAuthor(t *testing.T) {
	b, err := New(Config{Contacts: []Contact{{Name: "主控"}}, InlineQuotes: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ quoted, want string }{
		{"「甲：说明[叹气]」", "说明"},
		{"12345678901234567890:说明」", "说明"},
		{"123456789012345678901:说明」", "123456789012345678901:说明」"},
		{"没有作者的句子」", "没有作者的句子」"},
		{"甲：第一行\n第二行」", "第一行\n第二行"},
	} {
		r := b.Handle(epoch, direct(c.quoted+"\n- - - -\n本次回复"))
		if r.Action != "forward" || r.Body != "上一条你说的："+c.want+"\n本次回复" {
			t.Fatal(c, r)
		}
	}
}

func TestCompatibilityFormsOnlyForComparison(t *testing.T) {
	for _, pair := range [][2]string{
		{"编号①②③④", "编号1234"},
		{"工作ﬂow①", "工作flow1"},
		{"⓪⑩⑳㉑㉟㊱㊿", "0 10 20 21 35 36 50"},
		{"ⒶⓑⓏⓩ", "ＡＢzz"},
		{"ﬀ ﬁ ﬂ ﬃ ﬄ ﬅ ﬆ Ĳ ĳ", "FF fi fl ffi ffl st st ij ij"},
	} {
		if !similar(pair[0], pair[1], 100, false) || !similar(pair[1], pair[0], 100, false) {
			t.Fatal(pair)
		}
	}
	if similar("❶⓿", "10", 100, false) || similar("表㊿", "表5", 100, false) {
		t.Fatal("unrelated symbols or partial numbers matched")
	}
	b := testBridge(t)
	for _, test := range []struct{ ocr, copied, notice, want string }{
		{"编号①②③④", "编号1234", "", "编号1234"},
		{"工作ﬂow①", "工作flow1", "", "工作flow1"},
		{"工作flow1", "", "工作ﬂow①", "工作ﬂow①"},
		{"编号1234", "编号①②③④", "", "编号①②③④"},
	} {
		e := Event{Title: "主控", Side: "L", OCR: test.ocr, Copied: test.copied, Notified: test.notice}
		if r := b.HandleSelected(epoch, e); r.Action != "forward" || r.Body != test.want {
			t.Fatal(e, r)
		}
	}
}

func TestCompatibilityHistoryPreservesSelectedIdentity(t *testing.T) {
	b, err := New(Config{
		Contacts: []Contact{{Name: "工作flow1"}, {Name: "工作flow2"}},
		Groups:   []Group{{Name: "项目1", Self: "助手", Members: []string{"成员1"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []Event{
		{Title: "工作ﬂow①", Side: "L", Text: "/文件"},
		{Title: "工作flow1\n工作flow2", Side: "L", Text: "/取 文档.zip"},
		{Title: "项目①(2)", Sender: "成员1", Side: "L", Text: "@助手 你好"},
		{Title: "项目1(2)", Sender: "成员①", Side: "L", Text: "@助手 你好"},
	} {
		if r := b.HandleSelected(epoch, e); r.Action != "drop" || r.Reason != "unknown-peer" {
			t.Fatal(e, r)
		}
	}
	if how, _ := b.ObserveSelected(epoch, "工作ﬂow①", nil, false); how != "unknown-peer" {
		t.Fatal(how)
	}
	if how, rows := b.ObserveSelected(epoch, "工作flow1", []Event{direct("编号①②③")}, false); how != "first" || len(rows) != 0 {
		t.Fatal(how, rows)
	}
	after := []Event{direct("编号123"), direct("新")}
	if how, rows := b.ObserveSelected(epoch, "工作flow1", after, false); how != "overlap" || len(rows) != 1 || rows[0].Body != "新" {
		t.Fatal(how, rows)
	}
	if how, rows := b.ObserveSelected(epoch, "工作flow1", after, false); how != "overlap" || len(rows) != 0 {
		t.Fatal(how, rows)
	}
}
