package wxbridge

import "testing"

func TestControlGroupNicknameRouting(t *testing.T) {
	raw := []byte(`{"contacts":[{"name":"@主控"}],"groups":[{"name":"项目组","self":"@＠助手 ","members":["＠张三","@Alex"],"agent":"codex"}]}`)
	b, err := NewFromControl(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"@张三", "＠张三", "张 三"} {
		e := room("@助手 不转")
		e.Sender = name
		if got := b.HandleSelected(epoch, e); got.Reason != "unknown-peer" {
			t.Fatal("relaxed input nickname", got)
		}
	}
	e := room("")
	e.OCR = "@助手 请核对"
	if got := b.HandleSelected(epoch, e); got.Reason != "pending" || got.ReplyTo != "@主控" {
		t.Fatal(got)
	}
	for _, bad := range []string{
		`{"contacts":[],"groups":[{"name":"项目组","self":"助手","members":["张三","@张三"]}]}`,
		`{"contacts":[],"groups":[{"name":"项目组","self":"＠","members":["张三"]}]}`,
		`{"contacts":[],"groups":[{"name":"项目组","self":"助手","members":["@＠"]}]}`,
	} {
		if err := b.ReloadControl([]byte(bad)); err == nil {
			t.Fatal("bad group accepted", bad)
		}
	}
	plain := []byte(`{"contacts":[{"name":"@主控"}],"groups":[{"name":"项目组","self":"助手","members":["张三","Alex"],"agent":"codex"}]}`)
	if err := b.ReloadControl(plain); err != nil {
		t.Fatal(err)
	}
	if got := b.HandleSelected(epoch, direct("/确认")); got.Reason != "unknown-peer" {
		t.Fatal("private name was rewritten", got)
	}
	if got := b.HandleSelected(epoch, Event{Title: "@主控", Side: "L", Text: "/确认"}); got.Body != "张三：请核对" ||
		got.Thread != "ext-codex-g1" || got.Sender != "张三" {
		t.Fatal(got)
	}
}

func TestStableThreadsAcrossRosterChanges(t *testing.T) {
	b := testBridge(t)
	e := direct("@codex 选择")
	e.ID = "1"
	first := b.Handle(epoch, e)
	b.Handle(epoch, direct("/model temporary high"))
	const reordered = `{"contacts":[{"name":"Me","agent":"codex"},{"name":"主控","agent":"claude"},{"name":"第三人","agent":"claude"}]}`
	if err := b.ReloadControl([]byte(reordered)); err != nil {
		t.Fatal(err)
	}
	if r := b.Handle(epoch, e); r.Reason != "duplicate" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, direct("后续")); r.Thread != first.Thread || r.Model != "" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, Event{Title: "第三人", Side: "L", Text: "正文"}); r.Thread != "ext-claude-3" {
		t.Fatal(r)
	}
	if err := b.ReloadControl([]byte(`{"contacts":[{"name":"Me","agent":"claude"},{"name":"第四人"}]}`)); err != nil {
		t.Fatal(err)
	}
	if r := b.Handle(epoch, Event{Title: "Me", Side: "L", Text: "A"}); r.Thread != "ext-claude-2" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, Event{Title: "第四人", Side: "L", Text: "B"}); r.Thread != "ext-claude-4" {
		t.Fatal(r)
	}
	if err := b.ReloadControl([]byte("broken")); err == nil {
		t.Fatal("invalid roster accepted")
	}
	if err := b.ReloadControl([]byte(sampleControl)); err != nil {
		t.Fatal(err)
	}
	if r := b.Handle(epoch, direct("回来")); r.Thread != "ext-claude" {
		t.Fatal(r)
	}
}

func TestReloadWithdrawnGroupMember(t *testing.T) {
	b := testBridge(t)
	e := room("")
	e.OCR = "@助手 需确认的文本"
	if r := b.Handle(epoch, e); r.Reason != "pending" {
		t.Fatal(r)
	}
	s := `{"contacts":[{"name":"主控"}],"groups":[{"name":"项目组","self":"助手","members":["其他成员"],"agent":"codex"}]}`
	if err := b.ReloadControl([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if r := b.Handle(epoch, direct("/确认")); r.Action != "reply" || r.Body != "" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, room("@助手 内容")); r.Reason != "not-member" {
		t.Fatal(r)
	}
}
