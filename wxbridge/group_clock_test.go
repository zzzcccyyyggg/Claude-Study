package wxbridge

import (
	"testing"
	"time"
)

// A read-only injected clock can advance between the separate calls to
// GroupLimit.allow and GroupLimit.tell. It must never introduce a wait.
type groupReadClock struct {
	syntheticIntake
	t       *testing.T
	samples []time.Time
}

func (s *groupReadClock) WaitForFile(ms int) time.Time {
	s.t.Helper()
	if ms != 0 || len(s.samples) == 0 {
		s.t.Fatal("unexpected group clock operation", ms, len(s.samples))
	}
	now := s.samples[0]
	s.samples = s.samples[1:]
	return now
}

func TestGroupClockSeparateSamples(t *testing.T) {
	b := testBridge(t)
	b.ObserveSelected(epoch, "项目组(3)", nil, true)
	for range 3 {
		if r := b.HandleSelected(epoch, room("@助手 一条")); r.Action != "forward" {
			t.Fatal(r)
		}
	}
	if r := b.HandleSelected(epoch, room("@助手 超限")); r.Action != "reply" || r.Reason != "rate" {
		t.Fatal(r)
	}
	// The last rejection still falls inside the quota window, but the
	// separate warning check crosses the full minute since the last notice.
	start := epoch.Add(time.Minute - time.Millisecond)
	s := &groupReadClock{t: t, samples: []time.Time{start, epoch.Add(time.Minute)}}
	b.SetIntake(s)
	events := []Event{room("@助手 刚过边界")}
	_, items, _, _, err := b.ObserveGuardedAt(start, epoch.Add(58*time.Second), "项目组(3)", events, true, nil, -1)
	if err != nil || len(items) != 1 || items[0].Action != "reply" || items[0].Reason != "rate" || len(s.samples) != 0 {
		t.Fatal("reused the allow sample for tell or admitted a rejected message", items, err)
	}
	s.samples = []time.Time{epoch.Add(time.Minute)}
	events = append(events, room("@助手 下一条"))
	_, items, _, _, err = b.ObserveGuardedAt(start, epoch.Add(58*time.Second), "项目组(3)", events, true, nil, -1)
	if err != nil || len(items) != 1 || items[0].Action != "forward" || len(s.samples) != 0 {
		t.Fatal("successful admission must read the limiter clock once", items, err)
	}
}

func TestGroupClockDirect(t *testing.T) {
	b, err := New(Config{Groups: []Group{
		{Name: "项目组", Self: "助手", Target: "codex", Members: []string{"张三", "李四"}},
		{Name: "复核组", Self: "助手", Target: "codex", Members: []string{"张三", "李四"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	check := func(ms int, group, sender, action string) {
		t.Helper()
		e := room("@助手 确认收件")
		e.Title, e.Sender = group+"(3)", sender
		r := b.HandleSelected(epoch.Add(time.Duration(ms)*time.Millisecond), e)
		if r.Action != action || r.Peer != group || r.Sender != sender || action != "forward" && r.Reason != "rate" {
			t.Fatal(ms, group, sender, action, r)
		}
	}
	for range 3 {
		check(0, "项目组", "张三", "forward")
	}
	check(0, "项目组", "张三", "reply")
	check(0, "项目组", "李四", "forward")
	check(0, "复核组", "张三", "forward")
	check(59999, "项目组", "张三", "drop")
	check(60000, "项目组", "张三", "forward")
}
