package wxbridge

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTimingEarlyAndDeferred(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	queued := t0.Add(4 * time.Second)
	handoff := queued.Add(9 * time.Second)
	sent := handoff.Add(3 * time.Second)
	for _, tc := range []struct {
		ahead, backoff int
		early          bool
	}{
		{0, -1, true}, {0, 0, true}, {0, 1, false}, {1, -1, false}, {3, 0, false},
	} {
		m := QueueTiming(t0, queued, queued.Add(time.Duration(tc.backoff)*time.Second), tc.ahead)
		if m.Early != tc.early || (m.Measure(sent) != nil) != tc.early {
			t.Fatal(tc, m)
		}
		next := m.Submitted(handoff)
		if next.Submitted(sent) != next {
			t.Fatal("replaced a recorded handoff")
		}
		got := next.Measure(sent)
		if got == nil || got.At != sent.Unix() || got.Read == nil || *got.Read != 4 {
			t.Fatal(tc, got)
		}
		if tc.early {
			if next != m || got.Send != nil || got.Ack != 12 || got.Text() != "上一条：认消息 4 秒、回「已开始处理」12 秒" {
				t.Fatal(got)
			}
		} else if got.Send == nil || *got.Send != 9 || got.Ack != 3 || got.Text() != "上一条：认消息 4 秒、交给智能体 9 秒、回「已开始处理」3 秒" {
			t.Fatal(got)
		}
	}
	if QueueTiming(t0, queued, time.Time{}, -1) != (TimingMarks{}) || QueueTiming(t0, time.Time{}, time.Time{}, 0) != (TimingMarks{}) {
		t.Fatal("invalid admission")
	}
}

func TestTimingMissingAndClocks(t *testing.T) {
	at := time.Unix(100, 0)
	for _, tc := range []struct {
		marks TimingMarks
		now   time.Time
		want  string
	}{
		{TimingMarks{}, at, "null"},
		{TimingMarks{Seen: at, Queued: at}, at, "null"},
		{TimingMarks{Early: true, Queued: at}, time.Time{}, "null"},
		{TimingMarks{Early: true, Queued: at}, at, `{"ack":0,"at":100}`},
		{TimingMarks{Started: at}, at, `{"send":0,"ack":0,"at":100}`},
		{TimingMarks{Early: true, Started: at, Seen: at}, at, `{"read":0,"send":0,"ack":0,"at":100}`},
		{TimingMarks{Early: true, Queued: time.Unix(0, 0)}, at, `{"ack":100,"at":100}`},
		{TimingMarks{Queued: time.Unix(0, 0), Started: at, Seen: time.Unix(0, 0)}, at, `{"read":100,"send":0,"ack":0,"at":100}`},
		{TimingMarks{Seen: at, Queued: at.Add(500 * time.Millisecond), Started: at.Add(2 * time.Second)}, at.Add(4500 * time.Millisecond), `{"read":0,"send":2,"ack":2,"at":104}`},
		{TimingMarks{Seen: at, Queued: at.Add(-time.Second), Started: at.Add(-2 * time.Second)}, at.Add(-3 * time.Second), `{"read":0,"send":0,"ack":0,"at":97}`},
		{TimingMarks{Started: time.Unix(-4, 0)}, time.Unix(-1, 500000000), `{"send":0,"ack":4,"at":0}`},
	} {
		got := tc.marks.Measure(tc.now)
		raw, e := json.Marshal(got)
		if e != nil || string(raw) != tc.want {
			t.Fatal(tc, string(raw), e)
		}
		if got == nil && (got.Text() != "" || got.Suffix() != "") {
			t.Fatal("missing timing printed")
		}
		if got != nil && got.Suffix() != "；"+got.Text() {
			t.Fatal(got)
		}
	}
}

func TestTimingBridgeSummary(t *testing.T) {
	now := time.Unix(1700000000, 0)
	s := BridgeSummary{State: "running", Current: "codex", Queues: []QueueCount{{"codex", 1}, {"claude", 0}}, Pending: 2,
		LastIn: now.Add(-59 * time.Second), LastOut: now.Add(-2 * time.Minute),
		Notes:  []string{"lost-alignment", "send-unsure", "disk-low", "send-dropped"},
		Timing: QueueTiming(time.Time{}, now.Add(-time.Second), time.Time{}, 0).Measure(now)}
	want := "微信桥：运行中；当前目标 codex；排队 codex 1、claude 0；待发回 2 条；上次收到 0 分钟前，上次发出 2 分钟前；最近的问题：有话不确定发出去没有、通讯区的磁盘快满了、有话的收信人已不在名单里，没发；上一条：回「已开始处理」1 秒"
	if got := s.Text(now); got != want {
		t.Fatal(got)
	}
	s.Notes = nil
	s.Timing = nil
	s.LastIn, s.LastOut = time.Time{}, time.Unix(0, 0)
	if !strings.HasSuffix(s.Text(now), "上次收到 还没有，上次发出 还没有") {
		t.Fatal(s.Text(now))
	}
	s.Notes = []string{"unexpected message\nraw"}
	if !strings.HasSuffix(s.Text(now), "最近的问题：未知") {
		t.Fatal(s.Text(now))
	}
}
