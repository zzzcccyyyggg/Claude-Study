package wxbridge

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func afterSendBridge(t *testing.T) *Bridge {
	t.Helper()
	b, err := New(Config{Contacts: []Contact{{Name: "主控"}, {Name: "同事", Default: "codex"}},
		Groups: []Group{{Name: "项目组", Self: "助手", Members: []string{"张三"}, Target: "codex"}}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAfterSendChatState(t *testing.T) {
	b := afterSendBridge(t)
	want := []ChatPeer{{Name: "主控", Agent: "claude"}, {Name: "同事", Agent: "codex"}, {Name: "项目组", Agent: "codex", Group: true}}
	if got := b.ChatState(); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	if b.ExactPeer("主控", false) != "主控" || b.ExactPeer("项目组(3)", true) != "项目组" ||
		b.ExactPeer("项目组", true) != "" || b.ExactPeer("项目组(3)", false) != "" ||
		b.ExactPeer("主控(4)", false) != "" || b.ExactPeer("同事", true) != "" || b.ExactPeer("同亊", false) != "" {
		t.Fatal("incorrect exact selection")
	}
	now := time.Unix(1234, 0)
	b.ObserveSelected(now, "同事", nil, false)
	want[1].Baseline = true
	if b.CommitAfterSend("同事", []ChatRow{{"R", "答复"}}) {
		t.Fatal("empty history is not overlap")
	}
	r := b.HandleSelected(now, Event{ID: "a", Title: "主控", Side: "L", Text: "@codex 切换目标"})
	if r.Action != "forward" || r.Agent != "codex" {
		t.Fatal(r)
	}
	want[0].Agent = "codex"
	r = b.HandleSelected(now, Event{ID: "b", Title: "主控", Side: "L", Attachment: &Attachment{Name: "sample.txt", Data: []byte("sample")}})
	if r.Action != "buffer" {
		t.Fatal(r)
	}
	want[0].Waiting = true
	got := b.ChatState()
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
	got[0].Name = "changed"
	b.FlushPending(now.Add(time.Minute), false, false)
	want[0].Waiting = false
	if got = b.ChatState(); !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

func TestAfterSendDoesNotSwallowInput(t *testing.T) {
	b := afterSendBridge(t)
	now := time.Unix(200, 0)
	old := []ChatRow{{"L", "原始问题"}}
	if b.CommitAfterSend("主控", old) {
		t.Fatal("seeded a missing baseline")
	}
	b.ObserveSelected(now, "主控", []Event{{Side: "L", Text: "原始问题"}}, false)
	mixed := []ChatRow{{"L", "原始问题"}, {"R", "第一条回复"}, {"L", "另一个问题"}}
	for _, view := range [][]ChatRow{nil, {{"X", "bad"}}, {{"R", "画面不同"}}, mixed} {
		if b.CommitAfterSend("主控", view) {
			t.Fatal("unexpected commit", view)
		}
	}
	if !slices.Equal(b.routes[0].screen, chatHistory(old)) {
		t.Fatal("updated baseline after rejection")
	}
	if b.CommitAfterSend("同事", mixed[:2]) || b.CommitAfterSend("不存在", mixed[:2]) || !b.CommitAfterSend("主控", mixed[:2]) {
		t.Fatal("mismatched recipient")
	}
	if !b.CommitAfterSend("主控", mixed[:2]) || len(b.routes[0].screen) != 2 {
		t.Fatal("repeated unchanged view")
	}
	how, rows := b.ObserveSelected(now, "主控", []Event{{Side: "L", Text: "原始问题"}, {Side: "R", Text: "第一条回复"}, {Side: "L", Text: "另一个问题", ID: "follow"}}, false)
	if how != "overlap" || len(rows) != 1 || rows[0].Action != "forward" || rows[0].Body != "另一个问题" {
		t.Fatal(how, rows)
	}
}

func TestAfterSendGroupLimit(t *testing.T) {
	b := afterSendBridge(t)
	now := time.Unix(3000, 0)
	baseline := make([]Event, 50)
	for i := range baseline {
		baseline[i] = Event{Side: "L", Text: fmt.Sprintf("来信%02d", i), Sender: "张三"}
	}
	b.ObserveSelected(now, "项目组(3)", baseline, true)
	view := []ChatRow{{"L", "来信49"}, {"R", "收到"}}
	if b.CommitAfterSend("项目组(3)", view) || !b.CommitAfterSend("项目组", view) {
		t.Fatal("expected exact group name")
	}
	history := b.routes[2].screen
	if len(history) != 50 || history[0].text != "来信01" || history[49].text != "收到" {
		t.Fatal(history)
	}
	if b.CommitAfterSend("项目组", append(view, ChatRow{"L", "@助手 还有一条"})) {
		t.Fatal("consumed new incoming group message")
	}
}
