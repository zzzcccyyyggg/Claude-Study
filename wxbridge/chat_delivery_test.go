package wxbridge

import (
	"strings"
	"testing"
)

func TestChatTextReceipt(t *testing.T) {
	b := testBridge(t)
	left, right := ChatRow{"L", "问题"}, ChatRow{"R", "旧答复"}
	old := []ChatRow{left, right}
	idle := ChatCheck{After: old}
	sent := ChatCheck{After: []ChatRow{left, right, {"R", "辨认不清"}, {"L", "新问题"}}}
	draft := ChatCheck{Input: "发送(S)\n下次见"}
	button := draft
	button.Button = true
	changed := ChatCheck{Input: "SEND", Changed: true, After: []ChatRow{left, right, left}}
	for _, c := range []struct {
		checks []ChatCheck
		want   string
	}{
		{nil, "pending"}, {[]ChatCheck{sent}, "sent"}, {[]ChatCheck{draft, sent}, "sent"},
		{[]ChatCheck{idle, sent}, "sent"}, {[]ChatCheck{idle, idle}, "pending"}, {[]ChatCheck{idle, idle, sent}, "sent"},
		{[]ChatCheck{idle, idle, idle}, "unsure"}, {[]ChatCheck{changed, idle}, "unsure"},
		{[]ChatCheck{draft, idle}, "unsure"}, {[]ChatCheck{draft, {Input: "无关文字"}}, "unsure"},
		{[]ChatCheck{draft, draft}, "failed"}, {[]ChatCheck{draft, button}, "pending"},
		{[]ChatCheck{draft, button, sent}, "sent"}, {[]ChatCheck{draft, button, draft}, "failed"},
		{[]ChatCheck{draft, button, idle}, "unsure"},
		{[]ChatCheck{{After: []ChatRow{{"R", "下次见"}}}}, "sent"},
		{[]ChatCheck{{After: []ChatRow{{"R", "无关"}}}}, "pending"},
		{[]ChatCheck{{After: []ChatRow{{"L", "下次见"}}}}, "pending"},
	} {
		r, e := b.CheckDelivery("主控", "你好，下次见", false, ChatEvidence{Title: "主控", Before: old, Checks: c.checks})
		if e != nil || r.Status != c.want {
			t.Fatal(c, r, e)
		}
	}
	if !stillTyped("甲甲", "甲乙丙丁") || stillTyped("", "甲") || stillTyped("甲", "") {
		t.Fatal("prefix threshold")
	}
	if r, e := b.CheckDelivery("项目组", "五条消息", false, ChatEvidence{Title: "项目组(2)", Checks: []ChatCheck{{After: []ChatRow{{"R", "消息"}}}}}); e != nil || r.Status != "sent" {
		t.Fatal(r, e)
	}
	for _, title := range []string{"主机", "Me", "主控(2)", "主控\nMe", "项目组(2)", ""} {
		r, e := b.CheckDelivery("主控", "下次见", false, ChatEvidence{Title: title, Before: old, Checks: []ChatCheck{sent}})
		if e != nil || r.Reason != "wrong-chat" || r.Status != "failed" {
			t.Fatal(title, r, e)
		}
	}
}

func TestChatMediaReceipt(t *testing.T) {
	b := testBridge(t)
	old := []ChatRow{{"L", "问题"}}
	mine := ChatCheck{After: []ChatRow{{"R", "[图] 11"}}, Changed: true}
	foreign := ChatCheck{After: []ChatRow{{"L", "消息"}}, Changed: true}
	for _, c := range []struct {
		checks []ChatCheck
		want   string
	}{
		{nil, "pending"}, {[]ChatCheck{mine}, "sent"},
		{[]ChatCheck{{Cleared: true}}, "unsure"},
		{[]ChatCheck{{Cleared: true, Changed: true}}, "sent"},
		{[]ChatCheck{{Cleared: true, After: []ChatRow{{"L", "问题"}, {"R", "图"}}}}, "sent"},
		{[]ChatCheck{{Cleared: true, After: mine.After}}, "unsure"},
		{[]ChatCheck{foreign, {}}, "failed"},
		{[]ChatCheck{foreign, {Button: true}}, "pending"},
		{[]ChatCheck{foreign, {Button: true}, mine}, "sent"},
		{[]ChatCheck{foreign, {Button: true}, foreign}, "failed"},
	} {
		r, e := b.CheckDelivery("主控", "", true, ChatEvidence{Title: "主控", Before: old, Checks: c.checks})
		if e != nil || r.Status != c.want {
			t.Fatal(c, r, e)
		}
	}
	r, e := b.CheckDelivery("主控", "", true, ChatEvidence{Title: "主控", NotPasted: true})
	if e != nil || r.Reason != "not-pasted" || r.Status != "failed" {
		t.Fatal(r, e)
	}
}

func TestChatEvidenceBudget(t *testing.T) {
	b := testBridge(t)
	for _, ev := range []ChatEvidence{
		{Title: "主控", Before: make([]ChatRow, 51)},
		{Title: "主控", Before: []ChatRow{{"R", "\xff"}}},
		{Title: "主控", Checks: []ChatCheck{{After: []ChatRow{{"B", "无效"}}}}},
		{Title: "主控", Checks: make([]ChatCheck, 4)},
		{Title: "主控", Checks: []ChatCheck{{Input: strings.Repeat("x", 128<<10+1)}}},
		{Title: "主控", NotPasted: true},
	} {
		if _, e := b.CheckDelivery("主控", "测试", false, ev); e == nil {
			t.Fatal("invalid observation accepted")
		}
	}
	if _, e := b.CheckDelivery("主控", "", false, ChatEvidence{Title: "主控"}); e == nil {
		t.Fatal("empty reply")
	}
}
