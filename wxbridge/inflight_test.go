package wxbridge

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func inflightBridge(t *testing.T, private bool) *Bridge {
	t.Helper()
	cfg := Config{Groups: []Group{{Name: "项目组", Self: "助手", Members: []string{"张三", "Alex"}}}}
	if private {
		cfg.Contacts = []Contact{{Name: "主控"}, {Name: "同事"}}
	}
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestInflightGist(t *testing.T) {
	for _, c := range []struct{ s, want string }{
		{"  \n甲\t乙\x1c丙\u3000丁\u00a0", "甲 乙 丙 丁"},
		{" \n\t", ""},
		{strings.Repeat("字", 20), strings.Repeat("字", 20)},
		{strings.Repeat("字", 19) + "🌕尾", strings.Repeat("字", 19) + "🌕…"},
		{"左\x00右", ""},
		{"左\u202e右", ""},
		{"\xff", ""},
		{strings.Repeat("字", 21) + " 密码=测试字段", ""},
		{`{"token":"fixture"}`, ""},
	} {
		if got := InflightGist(c.s); got != c.want {
			t.Fatalf("gist %q, want %q", got, c.want)
		}
	}
}

func TestInflightMarkAndConsume(t *testing.T) {
	b := inflightBridge(t, true)
	now := time.Unix(100, 900_000_000)
	e := Event{ID: "abc", Title: "同事", Side: "L", Text: "/暂停"}
	m, ok := b.MarkInflight(now, e)
	if !ok || m != (InflightMark{Peer: "同事", T: 100, Text: "/暂停"}) {
		t.Fatal(m, ok)
	}
	if _, ok := b.MarkInflight(now, e); !ok {
		t.Fatal("mark consumed an ID")
	}
	for _, id := range []string{"", " ", strings.Repeat("a", 257), "n\n", "\xff"} {
		bad := e
		bad.ID = id
		if _, ok := b.MarkInflight(now, bad); ok || b.ConsumeInflight(m, id) {
			t.Fatalf("accepted invalid ID %q", id)
		}
	}
	for _, change := range []func(*InflightMark){
		func(v *InflightMark) { v.Group = true },
		func(v *InflightMark) { v.Sender = "张三" },
		func(v *InflightMark) { v.Peer = "同事 " },
		func(v *InflightMark) { v.Text = "token=fixture" },
	} {
		bad := m
		change(&bad)
		if b.ConsumeInflight(bad, e.ID) {
			t.Fatal("accepted changed marker")
		}
	}
	b.SetReady(false)
	if _, ok = b.MarkInflight(now, e); ok || b.ConsumeInflight(m, e.ID) {
		t.Fatal("accepted blocked route")
	}
	b.SetReady(true)
	if !b.ConsumeInflight(m, e.ID) || b.ConsumeInflight(m, e.ID) || b.Mode() != "auto" {
		t.Fatal("ID was not consumed exactly once")
	}
	if _, ok = b.MarkInflight(now, e); ok || b.HandleSelected(now, e).Reason != "duplicate" {
		t.Fatal("replayed interrupted input")
	}
	other := e
	other.Title = "主控"
	if _, ok = b.MarkInflight(now, other); !ok {
		t.Fatal("ID leaked across peers")
	}
	for i := 0; i < 49; i++ {
		if !b.ConsumeInflight(m, fmt.Sprintf("id-%d", i)) {
			t.Fatal(i)
		}
	}
	if b.ConsumeInflight(m, e.ID) || !b.ConsumeInflight(m, "last") || !b.ConsumeInflight(m, e.ID) {
		t.Fatal("expected FIFO history of 50 IDs")
	}
}

func TestInflightRecovery(t *testing.T) {
	b := inflightBridge(t, true)
	now := time.Unix(100, 0)
	e := Event{ID: "e1", Side: "L", Title: "同事", OCR: "可见\n内容", Copied: "其他文字"}
	m, ok := b.MarkInflight(now, e)
	if !ok || m.Text != "可见 内容" {
		t.Fatal(m)
	}
	end := now.Add(24 * time.Hour)
	if n := b.RecoverInflight(end, m); n.Problem != "restarted" || n.Kind != "notice" || n.To != "同事" || n.Reset || !strings.Contains(n.Text, "你的「可见 内容」") {
		t.Fatal(n)
	}
	if n := b.RecoverInflight(end.Add(time.Nanosecond), m); n != (InflightNotice{}) {
		t.Fatal(n)
	}
	if n := b.RecoverInflight(now.Add(-time.Minute), m); n.To != "同事" {
		t.Fatal(n)
	}
	if n := b.InflightError(m); n.To != "同事" || n.Problem != "handle-error" || !n.Reset || n.Kind != "" || strings.Contains(n.Text, "可见") {
		t.Fatal(n)
	}
	for _, raw := range []string{`{}`, `null`, `[]`, `{"t":null}`, `{"t":true}`, `{"t":1.5}`, `{"t":"2"}`, `{"t" :`, `{"t":0,"extra":1}`, `{"t":0,"t":1}`} {
		if n := b.RecoverInflightJSON(now, "同事", "", false, []byte(raw)); n != (InflightNotice{}) {
			t.Fatal(raw, n)
		}
	}
	for _, raw := range []string{`{"t":0}`, `{"t":0,"text":12}`, `{"t":0,"text":"密码=合成示例"}`} {
		if n := b.RecoverInflightJSON(now, "同事", "", false, []byte(raw)); !strings.Contains(n.Text, "一条消息") || strings.Contains(n.Text, "合成示例") {
			t.Fatal(n)
		}
	}
}

func TestInflightPrivateFields(t *testing.T) {
	b := inflightBridge(t, true)
	now := time.Unix(100, 0)
	for _, e := range []Event{
		{OCR: "样本", Copied: "口令=测试样本"},
		{OCR: "样本", Notified: "token=fixture"},
		{Text: "凭据示例 password=fixture"},
		{Media: true, OCR: "样本"},
		{Attachment: &Attachment{Name: "样本.txt", Data: []byte("fixture")}},
	} {
		e.ID, e.Title, e.Side = "e", "主控", "L"
		m, ok := b.MarkInflight(now, e)
		raw, _ := json.Marshal(m)
		if !ok || m.Text != "" || strings.Contains(string(raw), "样本") || strings.Contains(string(raw), "fixture") {
			t.Fatal("retained a restricted field")
		}
	}
}

func TestInflightGroupRules(t *testing.T) {
	b := inflightBridge(t, true)
	now := time.Unix(100, 0)
	e := Event{ID: "e", Side: "L", Title: "项目组(3)", Sender: "张三", Text: "@助手 汇总"}
	m, ok := b.MarkInflight(now, e)
	if !ok || !m.Group || m.Peer != "项目组" || m.Sender != "张三" {
		t.Fatal(m)
	}
	n := b.RecoverInflight(now, m)
	if n.To != "主控" || !strings.HasPrefix(n.Text, "[群「项目组」] 微信桥处理群里的") {
		t.Fatal(n)
	}
	if n = b.InflightError(m); n.To != "主控" || !n.Reset {
		t.Fatal(n)
	}
	hidden := inflightBridge(t, false)
	if n = hidden.RecoverInflight(now, m); n.To != "" || n.Text != "" || n.Problem != "restarted" {
		t.Fatal(n)
	}
	for _, wrong := range []string{"", "张三 ", "助手", "alex", "其它"} {
		bad := e
		bad.Sender = wrong
		mark := m
		mark.Sender = wrong
		if _, ok := b.MarkInflight(now, bad); ok || b.ConsumeInflight(mark, e.ID) || b.RecoverInflight(now, mark).To != "" {
			t.Fatal(wrong)
		}
	}
	e.Side = "R"
	if _, ok = b.MarkInflight(now, e); ok {
		t.Fatal("marked own bubble")
	}
	if err := b.ReloadControl([]byte(`{"contacts":[{"name":"主控"}],"groups":[{"name":"项目组","self":"助手","members":["李四"]}]}`)); err != nil {
		t.Fatal(err)
	}
	if b.ConsumeInflight(m, "e") || b.RecoverInflight(now, m).To != "" {
		t.Fatal("revoked member")
	}
}

func TestInflightSingleConsumption(t *testing.T) {
	b := inflightBridge(t, true)
	var wg sync.WaitGroup
	var consumed atomic.Int32
	for range 32 {
		wg.Go(func() {
			if b.ConsumeInflight(InflightMark{Peer: "主控", T: 100}, "same") {
				consumed.Add(1)
			}
		})
	}
	wg.Wait()
	if consumed.Load() != 1 {
		t.Fatal(consumed.Load())
	}
}
