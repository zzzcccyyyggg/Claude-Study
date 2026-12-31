package wxbridge

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

var epoch = time.Unix(1700000000, 0)

const sampleControl = `{"contacts":[{"name":"主控","agent":"claude"},{"name":"Me","agent":"codex","model":"Base","effort":"medium"}],"groups":[{"name":"项目组","self":"助手","members":["张三","Alex"],"agent":"codex"}]}`

func testBridge(t *testing.T) *Bridge {
	t.Helper()
	b, err := NewFromControl([]byte(sampleControl))
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func direct(s string) Event { return Event{Title: "主控", Side: "L", Text: s} }
func room(s string) Event {
	return Event{Title: "项目组（3）", Sender: "张三", Side: "L", Text: s}
}

func TestPrivateRoutingAndModes(t *testing.T) {
	b := testBridge(t)
	send := func(s string) Result { return b.Handle(epoch, direct(s)) }
	for _, c := range []struct{ text, action, thread, body string }{
		{"第一条", "forward", "ext-claude", "第一条"},
		{"＠CoDeX\n  格式[微笑]\n    内容[WIP]", "forward", "ext-codex", "  格式\n    内容[WIP]"},
		{"//compact", "forward", "ext-codex", "/compact"},
		{"/tmp/readme.md 看一下", "forward", "ext-codex", "/tmp/readme.md 看一下"},
		{"看 @data/transfer/in/demo.txt", "forward", "ext-codex", "看 data/transfer/in/demo.txt"},
		{"末尾 @人", "forward", "ext-codex", "末尾 @人 "},
		{"/停 现在", "reply", "ext-codex", ""},
		{"/不存在", "reply", "ext-codex", ""},
		{"／新 CLAUDE", "reply", "ext-claude", ""},
		{"@other 这句", "forward", "ext-claude", "@other 这句"},
		{"@codex", "reply", "ext-codex", ""},
		{"确认", "forward", "ext-codex", "确认"},
		{"李：旧话\n- - - -\n新话\r\n  缩进  ", "forward", "ext-codex", "新话\n  缩进"},
		{"[图片]", "reply", "ext-codex", ""},
	} {
		r := send(c.text)
		if r.Action != c.action || r.Thread != c.thread || r.Body != c.body {
			t.Fatalf("%q: %+v", c.text, r)
		}
	}
	if r := send("/状态 项目组"); r.Command != "status" || r.Action != "command" || r.Thread != "ext-codex-g1" || r.ReplyTo != "主控" {
		t.Fatal(r)
	}
	if !b.SetMode("manual", 0) || b.Mode() != "manual" || b.SetMode("other", 1) {
		t.Fatal("mode sequence")
	}
	if r := send("/新 claude"); r.Reason != "paused" {
		t.Fatal(r)
	}
	if r := send("/继续"); r.Mode != "auto" || r.Action != "reply" {
		t.Fatal(r)
	}
	if b.SetMode("manual", 0) || send("still").Agent != "codex" {
		t.Fatal("old mode request changed state")
	}
	if send("/pause").Mode != "manual" || !b.SetMode("auto", 1) {
		t.Fatal("pause")
	}
	b.SetReady(false)
	if r := send("工作"); r.Action != "reply" || r.Reason != "not-ready" {
		t.Fatal(r)
	}
	if r := send("重复"); r.Action != "drop" {
		t.Fatal(r)
	}
	b.SetReady(true)
	if send("工作").Action != "forward" {
		t.Fatal("ready")
	}
}

func TestSelectionAndControl(t *testing.T) {
	b := testBridge(t)
	for _, c := range []struct{ title, side, thread string }{
		{"主控\n?", "L", "ext-claude"}, {"主控(3)", "L", ""}, {"主控2", "L", ""}, {"王控", "L", "ext-claude"},
		{"Me 12:45", "L", "ext-codex-2"}, {"Ｍｅ", "L", "ext-codex-2"}, {"Ajoker", "L", ""}, {"主控\nMe", "L", "ext-claude"},
		{"项目组", "L", ""}, {"项目组[12]", "L", "ext-codex-g1"}, {"主控", "R", ""},
	} {
		r := b.Handle(epoch, Event{Title: c.title, Side: c.side, Sender: "张三", Text: "@助手 内容"})
		if c.thread == "" && r.Action != "drop" || c.thread != "" && (r.Action != "forward" || r.Thread != c.thread) {
			t.Fatal(c, r)
		}
	}
	ambiguous, err := New(Config{Contacts: []Contact{{Name: "主控"}, {Name: "主机"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"主控\n主机", "主机\n主控"} {
		e := Event{Title: title, Side: "L", Text: "标题复核"}
		if r := ambiguous.Handle(epoch, e); r.Peer != "主控" {
			t.Fatal("roster order", r)
		}
		if r := ambiguous.HandleSelected(epoch, e); r.Action != "drop" {
			t.Fatal("ambiguous selected chat", r)
		}
	}
	if r := ambiguous.Handle(epoch, Event{Title: "主人", Side: "L", Text: "内容"}); r.Action != "drop" {
		t.Fatal(r)
	}
	if _, err = NewFromControl([]byte(`{"contacts":[],"unexpected":true}`)); err == nil {
		t.Fatal("unknown control")
	}
	if _, err = New(Config{Contacts: []Contact{{Name: "A"}, {Name: "Ａ"}}}); err == nil {
		t.Fatal("duplicate")
	}
	disabled, err := NewFromControl([]byte(`{"private":false,"contacts":[],"group":false}`))
	if err != nil || disabled.Handle(epoch, direct("x")).Action != "drop" {
		t.Fatal(err)
	}
}

func TestEvidenceConfirmationAndRetry(t *testing.T) {
	b := testBridge(t)
	ev := Event{Title: "主控", Side: "L", ID: "a", OCR: "@codex 请帮我看一下", Copied: "另一条完全不相关的内容"}
	if r := b.Handle(epoch, ev); r.Action != "retry" {
		t.Fatal(r)
	}
	ev.Retried = true
	if r := b.Handle(epoch, ev); r.Reason != "pending" || r.Body != "" || r.ReplyTo != "主控" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, ev); r.Reason != "duplicate" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, direct("早")); r.Agent != "claude" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch.Add(599*time.Second), direct("确定。")); r.Agent != "codex" || r.Body != "请帮我看一下" {
		t.Fatal(r)
	}
	ev.ID = "b"
	ev.Copied = ""
	b.Handle(epoch, ev)
	if r := b.Handle(epoch.Add(10*time.Minute), direct("/ok")); r.Action != "reply" || r.Body != "" {
		t.Fatal(r)
	}
	for i, s := range []string{"第一", "第二"} {
		ev.ID = fmt.Sprint(i)
		ev.OCR = s
		if r := b.Handle(epoch, ev); r.Action != "reply" || i > 0 && !strings.HasSuffix(r.Reply, "（替换了上一条等确认的）") {
			t.Fatal(r)
		}
	}
	if r := b.Handle(epoch, direct("/取消")); r.Action != "reply" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, direct("确认")); r.Body != "确认" {
		t.Fatal(r)
	}
	ev.ID = ""
	ev.OCR = "核对内容"
	ev.Notified = "核对内容"
	if r := b.Handle(epoch, ev); r.Body != "核对内容" {
		t.Fatal(r)
	}
	ev.Notified += "…"
	if r := b.Handle(epoch, ev); r.Reason != "pending" {
		t.Fatal(r)
	}
	ev.Notified = ""
	ev.OCR = "/奢停"
	ev.Copied = "/暂停"
	if r := b.Handle(epoch, ev); r.Mode != "manual" {
		t.Fatal(r)
	}
}

func TestEventIDReplayGuardRejectsUnsafeIDs(t *testing.T) {
	b := testBridge(t)
	for _, id := range []string{" leading", "trailing ", "line\nfeed", "nul\x00byte", "密码=secret", "token=secret", "\xff"} {
		e := direct("不要处理")
		e.ID = id
		if r := b.Handle(epoch, e); r.Action != "drop" || r.Reason != "invalid-event" {
			t.Fatalf("unsafe id %q accepted: %+v", id, r)
		}
	}
	// A valid ID still deduplicates after it has been admitted.
	e := direct("只处理一次")
	e.ID = "wechat-msg-001"
	if r := b.Handle(epoch, e); r.Action != "forward" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, e); r.Reason != "duplicate" {
		t.Fatal(r)
	}
}

func TestGroupMembershipLimitsAndPrivateConfirmation(t *testing.T) {
	b := testBridge(t)
	g := room("@助手\u2005检查")
	g.Sender = "张王"
	if r := b.Handle(epoch, g); r.Reason != "not-member" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, room("原话：@助手\n- - - -\n新话")); r.Reason != "no-at" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, room("@助手 /暂停")); r.Action != "reply" || b.Mode() != "auto" {
		t.Fatal(r)
	}
	g = room("")
	g.OCR = "＠ 助手 核对一下"
	if r := b.Handle(epoch, g); r.ReplyTo != "主控" || r.Reason != "pending" {
		t.Fatal(r)
	}
	other := direct("/确认")
	other.Title = "Me"
	if r := b.Handle(epoch, other); r.Action != "reply" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, direct("/确认")); r.Peer != "项目组" || r.Thread != "ext-codex-g1" || r.Sender != "张三" || r.Body != "张三：核对一下" || r.ReplyTo != "主控" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, room("@助手 测试")); r.Body != "张三：测试" {
		t.Fatal(r)
	}
	for _, want := range []string{"reply", "drop"} {
		if r := b.Handle(epoch, room("@助手 测试")); r.Reason != "rate" || r.Action != want {
			t.Fatal(r)
		}
	}
	g = room("@助手 测试")
	g.Sender = "Ａ LE X"
	if r := b.Handle(epoch, g); r.Body != "Alex：测试" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch.Add(time.Minute), room("@助手 恢复")); r.Action != "forward" {
		t.Fatal(r)
	}
	only, err := NewFromControl([]byte(`{"private":false,"contacts":[],"groups":[{"name":"项目组","self":"助手","members":["张三"],"agent":"codex"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	g = room("")
	g.OCR = "@助手 不能发到群里"
	if r := only.Handle(epoch, g); r.Reason != "group-ocr-no-admin" || r.Reply != "" {
		t.Fatal(r)
	}
}

func TestModelAndThreadIsolation(t *testing.T) {
	b := testBridge(t)
	control := func(s string) Result { e := direct(s); e.Title = "Me"; return b.Handle(epoch, e) }
	if r := control("/模型"); r.Model != "base" || r.Effort != "medium" {
		t.Fatal(r)
	}
	if r := control("/模型 EXAMPLE-V1 ultra"); r.Model != "example-v1" || r.Effort != "ultra" {
		t.Fatal(r)
	}
	if r := control("/model invalid!"); r.Model != "example-v1" {
		t.Fatal(r)
	}
	if !b.SetBusy("ext-codex-2", true) || control("/model default").Model != "example-v1" {
		t.Fatal("busy model change")
	}
	if !b.SetBusy("ext-codex-2", false) || control("/model 默认").Model != "base" {
		t.Fatal("model reset")
	}
	if r := b.Handle(epoch, direct("@codex 工作")); r.Model != "" || r.Thread != "ext-codex" {
		t.Fatal(r)
	}
}

func TestConcurrentReplay(t *testing.T) {
	b := testBridge(t)
	e := direct("一个请求")
	e.ID = "same"
	results := make(chan Result, 32)
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() { results <- b.Handle(epoch, e) })
	}
	wg.Wait()
	close(results)
	sent := 0
	for r := range results {
		if r.Action == "forward" {
			sent++
		} else if r.Reason != "duplicate" {
			t.Fatal(r)
		}
	}
	if sent != 1 {
		t.Fatal(sent)
	}
	e.Title = "Me"
	if r := b.Handle(epoch, e); r.Action != "forward" {
		t.Fatal(r)
	}
}
