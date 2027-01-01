package wxbridge

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestSeenDecodeAndEncode(t *testing.T) {
	for _, raw := range [][]byte{nil, {}, []byte("null"), []byte("{}"), []byte("0"), []byte("\"x\""), []byte("[{}"), []byte("[]\nx"), {'[', '"', 255, '"', ']'}} {
		if seq := DecodeSeen(raw); seq != nil || string(EncodeSeen(seq)) != "null" {
			t.Fatalf("corrupt state %#v", seq)
		}
	}
	for _, raw := range []string{"[]", `[{},42,true,null,{"side":"L","text":null},{"Side":"L","text":"bad"},{"side":"R","Text":"bad"},{"side":"l","text":"bad"},{"side":"R","text":42}]`} {
		if seq := DecodeSeen([]byte(raw)); seq == nil || string(EncodeSeen(seq)) != "[]" {
			t.Fatalf("expected empty %#v", seq)
		}
	}
	seq := DecodeSeen([]byte(`[{"side":"L","text":"A < & >","sender":"ignore","id":"p"},{"side":"R","text":"","y":5},false,{"side":"L","text":"中文🙂"}]`))
	if !slices.Equal(seq, []ChatRow{{"L", "A < & >"}, {"R", ""}, {"L", "中文🙂"}}) {
		t.Fatal(seq)
	}
	if got := string(EncodeSeen(seq[:1])); got != "[\n {\n  \"side\": \"L\",\n  \"text\": \"A < & >\"\n }\n]" {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(seq, DecodeSeen(EncodeSeen(seq))) {
		t.Fatal("round trip")
	}
}

func TestSeenPlanAndPrefix(t *testing.T) {
	old := make([]ChatRow, 61)
	for i := range old {
		old[i] = ChatRow{"L", fmt.Sprintf("编号%d", i)}
	}
	rows := DecodeSeen(EncodeSeen(old))
	if len(rows) != 61 {
		t.Fatal("trimmed while loading")
	}
	now := append(slices.Clone(old[59:]), ChatRow{"R", "我的答复"}, ChatRow{"L", "下一条"})
	p := PlanSeen(rows, now)
	if p.How != "overlap" || !slices.Equal(p.Base, old) || !slices.Equal(p.New, now[2:]) {
		t.Fatal(p)
	}
	rows[60].Text = "changed"
	now[2].Text = "changed"
	got := p.Commit(1)
	if len(got) != 50 || got[0] != old[12] || got[48] != old[60] || got[49].Text != "我的答复" {
		t.Fatal(got)
	}
	got[49].Text = "changed"
	if p.Commit(0)[49] != old[60] || p.Commit(-1)[49].Text != "我的答复" || p.Commit(99)[49].Text != "下一条" {
		t.Fatal("slice or alias")
	}

	first := PlanSeen(nil, nil)
	if first.How != "first" || len(first.New) != 0 || first.Commit() == nil {
		t.Fatal(first)
	}
	empty := PlanSeen(first.Commit(), old)
	if empty.How != "empty" || len(empty.Base) != 0 || len(empty.New) != 61 || len(empty.Commit()) != 50 {
		t.Fatal(empty)
	}
	lost := PlanSeen(old, []ChatRow{{"R", "新画面"}})
	if lost.How != "lost" || len(lost.New) != 0 || !slices.Equal(lost.Commit(0), lost.Base) {
		t.Fatal(lost)
	}
}

func TestSeenLoadExportIsolation(t *testing.T) {
	b := testBridge(t)
	raw := EncodeSeen([]ChatRow{{"L", "已有内容"}})
	if !b.LoadSeen("主控", false, raw) {
		t.Fatal("exact private")
	}
	for _, bad := range []struct {
		title string
		group bool
	}{{"主控", true}, {"主 控", false}, {"me", false}, {"项目组", true}, {"项目组(3)", false}, {"未配置", false}} {
		if b.LoadSeen(bad.title, bad.group, nil) {
			t.Fatal("inexact load", bad)
		}
		if _, ok := b.ExportSeen(bad.title, bad.group); ok {
			t.Fatal("inexact export", bad)
		}
	}
	if got, ok := b.ExportSeen("项目组（3）", true); !ok || string(got) != "null" {
		t.Fatal("cross peer", string(got))
	}
	if got, ok := b.ExportSeen("主控", false); !ok || string(got) != string(raw) {
		t.Fatal("changed by rejected load")
	}
	if how, out := b.ObserveSelected(epoch, "主控", []Event{direct("已有内容"), direct("新内容")}, false); how != "overlap" || len(out) != 1 || out[0].Body != "新内容" {
		t.Fatal(how, out)
	}
	b.LoadSeen("主控", false, []byte("broken"))
	if how, out := b.ObserveSelected(epoch, "主控", []Event{direct("不要转发")}, false); how != "first" || len(out) != 0 {
		t.Fatal(how, out)
	}
	b.LoadSeen("主控", false, []byte("[]"))
	if how, out := b.ObserveSelected(epoch, "主控", []Event{direct("空屏后的第一条")}, false); how != "empty" || len(out) != 1 {
		t.Fatal(how, out)
	}
	e := direct("直接事件")
	e.ID = "message-id"
	if b.HandleSelected(epoch, e).Action != "forward" || !b.LoadSeen("主控", false, raw) || b.HandleSelected(epoch, e).Reason != "duplicate" {
		t.Fatal("reset message identifiers")
	}
}

func TestSeenGuardStopsBeforeFailureOrAfterRecoveryMark(t *testing.T) {
	for _, failed := range []bool{false, true} {
		b := testBridge(t)
		b.LoadSeen("主控", false, EncodeSeen([]ChatRow{{"R", "锚点"}}))
		view := []Event{{Side: "R", Text: "锚点"}, direct("一"), {Side: "R", Text: "答复"}, direct("二"), direct("三")}
		cutoff := 3
		fault := errors.New("saving failed")
		if failed {
			cutoff = -1
		}
		before := func(i int) error {
			if i == 3 {
				if len(b.routes[0].screen) != 3 {
					t.Error("guard observed uncommitted tail")
				}
				return fault
			}
			return nil
		}
		how, out, stopped, err := b.ObserveGuarded(epoch, "主控", view, false, before, cutoff)
		if stopped == failed || (err == fault) != failed || how != "overlap" || len(out) != 1 || out[0].Body != "一" {
			t.Fatal(how, out, stopped, err)
		}
		raw, _ := b.ExportSeen("主控", false)
		replay := testBridge(t)
		replay.LoadSeen("主控", false, raw)
		how, out = replay.ObserveSelected(epoch, "主控", view, false)
		want := 1
		if failed {
			want = 2
		}
		if how != "overlap" || len(out) != want || out[want-1].Body != "三" {
			t.Fatal(how, out)
		}
		if _, out = replay.ObserveSelected(epoch, "主控", view, false); len(out) != 0 {
			t.Fatal("repeated", out)
		}
	}
}

func TestSeenPrivateLostAlignment(t *testing.T) {
	for _, tc := range []struct {
		name   string
		rows   []Event
		manual bool
		warn   bool
	}{
		{"clipped", []Event{direct("露出的半句"), {Side: "R", Text: "第二段答复"}}, false, false},
		{"outgoing", []Event{{Side: "R", Text: "第一段答复"}, {Side: "R", Text: "第二段答复"}}, false, false},
		{"old", []Event{{Side: "R", Text: "右侧"}, direct("已读 内容Ａ")}, false, false},
		{"manual", []Event{direct("顶部"), direct("未见提问")}, true, false},
		{"multiple", []Event{direct("顶部"), direct("未见提问"), direct("还有一句")}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := testBridge(t)
			b.ObserveSelected(epoch, "主控", []Event{direct("已读内容a"), direct("旧屏末尾")}, false)
			if tc.manual && !b.SetMode("manual", 1) {
				t.Fatal("manual mode failed")
			}
			guard := func(int) error {
				t.Fatal("processed a bubble from a lost private screen")
				return nil
			}
			how, got, stopped, err := b.ObserveGuarded(epoch, "主控", tc.rows, false, guard, -1)
			if err != nil || stopped || how != "lost" || !tc.warn && len(got) != 0 {
				t.Fatal(how, got, err)
			}
			if tc.warn && (len(got) != 1 || got[0].Reason != "lost-alignment" || got[0].ReplyTo != "主控" ||
				got[0].Reply != "画面对不上，可能漏了消息；没收到「已送达」的请重发") {
				t.Fatal(got)
			}
			saved, ok := b.ExportSeen("主控", false)
			next := testBridge(t)
			if !ok || !next.LoadSeen("主控", false, saved) {
				t.Fatal("missing private baseline")
			}
			if how, items, _, err := next.ObserveGuarded(epoch, "主控", tc.rows, false, guard, -1); err != nil || how != "overlap" || len(items) != 0 {
				t.Fatal("lost private frame repeated after reload", how, items, err)
			}
		})
	}
}

func TestSeenLostGroupCommitsFullFrame(t *testing.T) {
	const title = "项目组（3）"
	for _, mode := range []string{"failure", "recovered", "legacy"} {
		b := testBridge(t)
		b.LoadSeen(title, true, EncodeSeen([]ChatRow{{"R", "旧画面"}}))
		stranger := room("@助手 忽略")
		stranger.Sender = "未配置"
		view := []Event{stranger, room("@助手 已处理"), room("@助手 中断"), room("@助手 尾部")}
		observe := b.ObserveGuardedAt
		if mode == "legacy" {
			observe = b.ObserveGuardedAtLegacy
		}
		fault := errors.New("saving failed")
		stop := 2
		if mode == "failure" {
			stop = -1
		}
		before := func(i int) error {
			if i == 0 {
				t.Error("stranger reached prewrite")
			}
			if i == 2 {
				return fault
			}
			return nil
		}
		how, out, stopped, mention, err := observe(epoch, time.Time{}, title, view, true, before, stop)
		if how != "lost" || !mention || len(out) != 1 || out[0].BubbleIndex != 1 || out[0].Action != "forward" || stopped != (stop >= 0) || (err == fault) != (stop < 0) {
			t.Fatal(mode, how, out, stopped, err)
		}
		raw, _ := b.ExportSeen(title, true)
		replay := testBridge(t)
		replay.LoadSeen(title, true, raw)
		how, out = replay.ObserveSelected(epoch, title, view, true)
		want := 0
		if mode == "legacy" {
			want = 1
		}
		if how != "overlap" || len(out) != want {
			t.Fatal(mode, how, out)
		}
	}
}
