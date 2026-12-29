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
