package wxbridge

import (
	"strings"
	"testing"
)

func TestUnicodeComparisonText(t *testing.T) {
	for _, v := range []struct{ in, want string }{
		{"简 体 ＡＢＣ", "简体abc"},
		{"Ａ\u200B\u030A", "å"},
		{"Ａ \u030A", "a\u030a"}, // whitespace is removed after composition
		{"e\u0301\u200dE\u0301", "éé"},
		{"E\u0301\u0323", "ẹ\u0301"},
		{"a\u0308\u0301", "ä\u0301"},
		{"\u0301\u0323", "\u0323\u0301"},
		{"\u0344", "\u0308\u0301"}, // composition exclusion
		{"½℉㎏㎞㏄Ⅻ", "1⁄2°fkgkmccxii"},
		{"㍿㌕", "株式会社キログラム"},
		{"ｼﾝｶﾝｾﾝ ｶﾞ", "シンカンセンガ"},
		{"가각힣", "가각힣"},
		{"ㄱㅏ", "가"},
		{"①⑽𝐀ℤ𝟏Ⓩ", "1(10)az1z"},
		{"\u000b\u001c\u001d\u001e\u001f\u0085\u2000\u2028\u202f\u3000", ""},
		{"Σ ΣΣ", "σσς"},
		{"ΟΣ’", "ος’"},
		{"ΑΣ\u0301Α", "ασ\u0301α"},
		{"İ Straße ẞ", "i\u0307straßeß"},
		{"A\u2060B\ufeffC\u200cD", "abcd"},
	} {
		if got := ComparisonText(v.in); got != v.want {
			t.Errorf("ComparisonText(%q) = %q, want %q", v.in, got, v.want)
		}
	}
	// Lowercase is intentionally not full Unicode case folding.
	for _, v := range [][2]string{{"ß", "SS"}, {"❶", "1"}, {"а", "a"}, {"∕", "/"}, {"ς", "σ"}} {
		if similar(v[0], v[1], 100, false) {
			t.Errorf("unrelated characters were collapsed: %q", v)
		}
	}
	for cp := rune(hangulBase); cp < hangulBase+hangulCount; cp++ {
		if got := ComparisonText(string(cp)); got != string(cp) {
			t.Fatalf("Hangul %U returned %q", cp, got)
		}
	}
}

func TestUnicodePreservesOriginalAndLegacyComparison(t *testing.T) {
	const raw = "𝐀𝐁𝐂𝐗𝐘𝐙𝟏𝟐"
	const ocr = "ABCXYZ12"
	b, old := testBridge(t), testBridge(t)
	old.SetLegacyComparison(true)
	e := Event{Title: "主控", Side: "L", OCR: ocr, Copied: raw}
	if got := old.HandleSelected(epoch, e); got.Action != "retry" {
		t.Fatal(got)
	}
	if got := b.HandleSelected(epoch, e); got.Action != "forward" || got.Body != raw {
		t.Fatal(got)
	}
	e.Notified, e.Copied = e.Copied, ""
	if got := b.HandleSelected(epoch, e); got.Body != raw {
		t.Fatal(got)
	}
	if got := old.HandleSelected(epoch, e); got.Reason != "pending" {
		t.Fatal(got)
	}
	if err := old.ReloadControl([]byte(sampleControl)); err != nil {
		t.Fatal(err)
	}
	evidence := ChatEvidence{Title: "主控", Checks: []ChatCheck{{After: []ChatRow{{Side: "R", Text: ocr}}}}}
	for _, v := range []struct {
		b             *Bridge
		sent, aligned string
	}{{b, "sent", "overlap"}, {old, "pending", "lost"}} {
		got, err := v.b.CheckDelivery("主控", raw, false, evidence)
		if err != nil || got.Status != v.sent {
			t.Fatal(got, err)
		}
		v.b.ObserveSelected(epoch, "主控", []Event{direct(raw)}, false)
		how, _ := v.b.ObserveSelected(epoch, "主控", []Event{direct(ocr)}, false)
		if how != v.aligned {
			t.Fatal(how)
		}
	}
	old.SetLegacyComparison(false)
	if got := old.HandleSelected(epoch, e); got.Body != raw {
		t.Fatal(got)
	}
	if got := b.HandleSelected(epoch, direct("㍿ A\u030A K İ Ⅻ")); got.Body != "㍿ A\u030A K İ Ⅻ" {
		t.Fatal(got)
	}
	// One normalization pass suffices for history. decide._close performs
	// another pass through similarity, e.g. after removing internal spaces.
	left, right := "①Ａ ̊②Ａ ̊③Ａ ̊", "1Å2Å3Å"
	if similar(left, right, 90, false) || !similar(left, right, 85, true) {
		t.Fatal("wrong normalization order")
	}
}

func TestUnicodeIdentityIsNeverAComparisonKey(t *testing.T) {
	b, err := New(Config{
		Contacts: []Contact{{Name: "客户Å"}, {Name: "客户A\u030A"}},
		Groups:   []Group{{Name: "项目ABC", Self: "助手", Members: []string{"成员株式会社"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, legacy := range []bool{false, true} {
		b.SetLegacyComparison(legacy)
		first := b.HandleSelected(epoch, Event{Title: "客户Å", Side: "L", Text: "正文"})
		second := b.HandleSelected(epoch, Event{Title: "客户A\u030A", Side: "L", Text: "正文"})
		if first.Action != "forward" || second.Action != "forward" || first.Thread == second.Thread {
			t.Fatal(first, second)
		}
		for _, e := range []Event{
			{Title: "客户Å", Side: "L", Text: "/文件"},
			{Title: "项目𝐀𝐁𝐂(2)", Side: "L", Sender: "成员株式会社", Text: "@助手 忽略"},
			{Title: "项目ABC(2)", Side: "L", Sender: "成员㍿", Text: "@助手 忽略"},
		} {
			if got := b.HandleSelected(epoch, e); got.Reason != "unknown-peer" {
				t.Fatal(e, got)
			}
		}
		if how, _ := b.ObserveSelected(epoch, "客户Å", nil, false); how != "unknown-peer" {
			t.Fatal(how)
		}
		for _, wrong := range []string{"客户A\u030A", "客户Å"} {
			got, e := b.CheckDelivery("客户Å", "答复", false, ChatEvidence{Title: wrong, Checks: []ChatCheck{{After: []ChatRow{{Side: "R", Text: "答复"}}}}})
			if e != nil || got.Reason != "wrong-chat" {
				t.Fatal(got, e)
			}
		}
	}
}

func TestUnicodeLongInputComparison(t *testing.T) {
	if !similar(strings.Repeat("㍿", 2000), strings.Repeat("株式会社", 2000), 100, false) {
		t.Fatal("long exact match")
	}
	if similar(strings.Repeat("㍿", 2000), strings.Repeat("株式会社", 2000)+"A", 90, false) {
		t.Fatal("distance limit bypassed")
	}
	marks := strings.Repeat("\u0315\u0323", 4096)
	if got := ComparisonText(marks); got != strings.Repeat("\u0323", 4096)+strings.Repeat("\u0315", 4096) {
		t.Fatal("combining sequence reordered incorrectly")
	}
}

func TestUnicodeObservationKeysAndExactNotification(t *testing.T) {
	if got := currentComparison.inputContents("ＡΣ\n𝐒𝐄𝐍𝐃\nΑ"); got != "aσα" {
		t.Fatal(got)
	}
	if got := WindowState([]string{"𝐒𝐞𝐚𝐫𝐜𝐡"}, 800); got != "主界面" {
		t.Fatal(got)
	}
	// Normalized equality selects a candidate. Exact content still matters.
	report, err := SummarizeNotifications([]NotifyEvent{{Body: "ABC"}, {Body: "𝐀𝐁𝐂"}}, []string{"𝐀𝐁𝐂", "ABC"})
	if err != nil || report.Complete != 1 {
		t.Fatal(report, err)
	}
}
