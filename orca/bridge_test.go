package orca

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func submit(t *testing.T, b *Bridge, key, thread string) Receipt {
	t.Helper()
	r, e := b.SubmitOnce(key, "space", thread, "codex", "local event "+key)
	if e != nil || r.ID == "" || r.Session == "" {
		t.Fatal(r, e)
	}
	return r
}

func TestIndependentRoutesAndDedup(t *testing.T) {
	b := New()
	a := submit(t, b, "1", "ext-codex-g1")
	c := submit(t, b, "1", "ext-codex-g2")
	if a.Session == c.Session || a.Position != 1 || !b.Ready(a.ID) || !b.Ready(c.ID) {
		t.Fatal(a, c)
	}
	if dup := submit(t, b, "1", a.Sender); !dup.Duplicate || dup.ID != a.ID {
		t.Fatal(dup)
	}
	if _, e := b.SubmitOnce("1", "space", a.Sender, "codex", "changed"); e != ErrConflict {
		t.Fatal(e)
	}
	if e := b.Bind("space", "third", "codex", a.Session); e != ErrConflict {
		t.Fatal(e)
	}
	if e := b.Bind("space", a.Sender, "codex", "another"); e != ErrConflict {
		t.Fatal(e)
	}
	d := submit(t, b, "2", a.Sender)
	if d.Session != a.Session || d.Position != 2 || b.Ready(d.ID) || b.Begin(d.ID) || b.Complete(d.ID, "early") != ErrNotReady {
		t.Fatal("out of order")
	}
	if !b.Begin(a.ID) || b.Begin(a.ID) || b.Ready(a.ID) {
		t.Fatal("double claim")
	}
	if b.Complete(c.ID, "answer c") != nil || b.Complete(a.ID, "answer a") != nil || !b.Ready(d.ID) {
		t.Fatal("completion")
	}
	if b.Complete(a.ID, "again") != ErrNotReady {
		t.Fatal("duplicate completion")
	}
	first, ok := b.Peek()
	if !ok || first.Sender != c.Sender || first.RequestID != c.ID || first.Text != "answer c" || b.Ack(a.ID) {
		t.Fatal(first)
	}
	if !b.Ack(first.ID) || b.Ack(first.ID) {
		t.Fatal("duplicate delivery")
	}
	if replies := b.Drain(); len(replies) != 1 || replies[0].Sender != a.Sender || replies[0].Text != "answer a" {
		t.Fatal(replies)
	}
	if dup := submit(t, b, "1", a.Sender); !dup.Duplicate || dup.ID != a.ID {
		t.Fatal("forgot acknowledged request")
	}
}
func TestQueueCapacityAndInterruption(t *testing.T) {
	b := New()
	var head Receipt
	for i := 0; i < QueueLimit; i++ {
		q := submit(t, b, fmt.Sprint(i), "same")
		if q.Position != i+1 {
			t.Fatal(q)
		}
		if i == 0 {
			head = q
		}
	}
	if _, e := b.Submit("space", "same", "codex", "extra"); e != ErrFull {
		t.Fatal(e)
	}
	if !submit(t, b, "0", "same").Duplicate {
		t.Fatal("full queue rejected replay")
	}
	if !b.Begin(head.ID) || b.Confirm(head.ID, "") != nil {
		t.Fatal("handoff")
	}
	if n := b.Stop("space", "same", "codex"); n != 4 {
		t.Fatal(n)
	}
	if b.Complete(head.ID, "done") != nil {
		t.Fatal("lost in-flight reply")
	}
	fresh := submit(t, b, "new", "same")
	if b.SetAvailable("space", false) != nil || b.Ready(fresh.ID) || b.Begin(fresh.ID) {
		t.Fatal("disabled link accepted work")
	}
	if _, e := b.Submit("space", "same", "codex", "blocked"); e != ErrUnavailable {
		t.Fatal(e)
	}
	if b.SetAvailable("space", true) != nil || !b.Ready(fresh.ID) || !b.Interrupt(fresh.ID) || b.Interrupt(fresh.ID) {
		t.Fatal("interrupt")
	}
	if b.Complete(fresh.ID, "late") != ErrNotReady {
		t.Fatal("late answer")
	}
}

func TestConcurrentClaim(t *testing.T) {
	b := New()
	var wg sync.WaitGroup
	var claims, completed atomic.Int32
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			q, e := b.SubmitOnce("key", "space", "thread", "agent", "request")
			if e != nil {
				t.Error(e)
				return
			}
			if !b.Begin(q.ID) {
				return
			}
			claims.Add(1)
			if b.Complete(q.ID, "result") == nil {
				completed.Add(1)
			}
		}()
	}
	wg.Wait()
	if claims.Load() != 1 || completed.Load() != 1 || len(b.Drain()) != 1 {
		t.Fatal("duplicate claim")
	}
}

func TestRetryAndCrashRecovery(t *testing.T) {
	now := time.Unix(120, 0).UTC()
	clock := func() time.Time { return now }
	b := NewWithClock(clock)
	retry := submit(t, b, "1", "a")
	uncertain := submit(t, b, "2", "b")
	waiting := submit(t, b, "3", "c")
	queued := submit(t, b, "4", "b")
	for _, q := range []Receipt{retry, uncertain, waiting} {
		if !b.Begin(q.ID) {
			t.Fatal(q)
		}
	}
	if e := b.Observe(retry.ID, Observation{Accepted: true, Observation: "permission", RequestID: "ticket"}); e != nil {
		t.Fatal(e)
	}
	if e := b.Observe(waiting.ID, Observation{Accepted: true, Stages: []string{"turn_started"}}); e != nil {
		t.Fatal(e)
	}
	raw, e := b.Snapshot()
	if e != nil {
		t.Fatal(e)
	}
	b, e = RestoreWithClock(raw, clock)
	if e != nil {
		t.Fatal(e)
	}
	fault, ok := b.Peek()
	if !ok || fault.Kind != "error" || fault.RequestID != uncertain.ID || !b.Ready(queued.ID) {
		t.Fatal(fault)
	}
	if b.Ready(waiting.ID) || b.Begin(retry.ID) || b.Complete(retry.ID, "early") != ErrNotReady {
		t.Fatal("unsafe replay")
	}
	if b.Confirm(retry.ID, "other") != ErrConflict || b.Confirm(retry.ID, "ticket") != nil {
		t.Fatal("receipt mismatch")
	}
	if b.Complete(retry.ID, "done") != nil || b.Complete(waiting.ID, "done") != nil {
		t.Fatal("could not finish")
	}
	again, e := b.Snapshot()
	if e != nil {
		t.Fatal(e)
	}
	restored, e := Restore(again)
	if e != nil || len(restored.Drain()) != 3 {
		t.Fatal(e)
	}
	if _, e = Restore(bytes.Replace(raw, []byte("session-"), []byte("changed-"), 1)); e != ErrSnapshot {
		t.Fatal("route mismatch")
	}
	if _, e = Restore(append(raw, 'x')); e != ErrSnapshot {
		t.Fatal(e)
	}
}

func TestDeferralAndObservation(t *testing.T) {
	now := time.Unix(50, 0)
	b := NewWithClock(func() time.Time { return now })
	q := submit(t, b, "1", "work")
	for _, seconds := range []int{10, 30, 60, 120, 300, 300} {
		if !b.Begin(q.ID) || b.Fail(q.ID, "busy", "") != nil || b.Ready(q.ID) {
			t.Fatal("busy")
		}
		p, ok := b.Progress(q.ID)
		if !ok || p.Next.Sub(now) != time.Duration(seconds)*time.Second {
			t.Fatal(p)
		}
		now = p.Next
	}
	if !b.Begin(q.ID) || b.Observe(q.ID, Observation{Accepted: true, Provider: "old-host"}) != nil {
		t.Fatal("older provider")
	}
	if e := b.Fail(q.ID, "unreachable", ""); e != nil {
		t.Fatal(e)
	}
	p, _ := b.Progress(q.ID)
	if p.Phase != "sent" || b.Begin(q.ID) {
		t.Fatal("collection retried the action")
	}
	if b.Complete(q.ID, "done") != nil {
		t.Fatal("collect")
	}
	for i, o := range []Observation{{Accepted: false}, {Accepted: true, Observation: "incarnation_replaced"}} {
		q := submit(t, b, fmt.Sprint(i+2), "work")
		if !b.Begin(q.ID) || b.Observe(q.ID, o) != nil {
			t.Fatal(o)
		}
	}
	if replies := b.Drain(); len(replies) != 3 || replies[1].Kind != "error" || replies[2].Kind != "error" {
		t.Fatal(replies)
	}
}
func TestSplitAndPace(t *testing.T) {
	parts, truncated := Split("测试", "codex", "")
	if truncated || len(parts) != 1 || parts[0] != "[codex] 测试" {
		t.Fatal(parts)
	}
	for _, size := range []int{1800, 3500, 5800} {
		parts, truncated = Split(strings.Repeat("测", size), "codex", "同事")
		if truncated != (size == 5800) || len(parts) > 3 {
			t.Fatal(len(parts), truncated)
		}
		for _, p := range parts {
			if !strings.HasPrefix(p, "同事（") || !utf8.ValidString(p) || utf8.RuneCountInString(p) > 1500 {
				t.Fatal("bad split")
			}
		}
	}
	var p Pacer
	now := time.Unix(0, 0)
	for i := 0; i < 15; i++ {
		if !p.Reserve(now) || p.Reserve(now) {
			t.Fatal(i)
		}
		now = now.Add(2 * time.Second)
	}
	if p.Wait(now) != 30*time.Second || !p.Reserve(now.Add(30*time.Second)) {
		t.Fatal("rolling window")
	}
}
func TestFileScanner(t *testing.T) {
	var s FileScanner
	at := time.Unix(5, 0)
	f := FileMeta{"a.txt", 2, 1}
	if len(s.Scan(at, []FileMeta{f})) != 0 {
		t.Fatal("unstable file")
	}
	at = at.Add(3 * time.Second)
	if len(s.Scan(at, []FileMeta{f})) != 1 {
		t.Fatal("stable file")
	}
	if _, e := s.Record(at, f, []byte("x")); e != ErrInvalid {
		t.Fatal(e)
	}
	if ok, e := s.Record(at, f, []byte("xy")); !ok || e != nil {
		t.Fatal(ok, e)
	}
	if len(s.Scan(at, []FileMeta{f})) != 0 {
		t.Fatal("duplicate metadata")
	}
	f.ModifiedNS++
	s.Scan(at, []FileMeta{f})
	at = at.Add(4 * time.Second)
	s.Scan(at, []FileMeta{f})
	if ok, e := s.Record(at, f, []byte("xy")); ok || e != nil {
		t.Fatal("touch duplicated file", e)
	}
	var candidates []FileMeta
	for i := 8; i > 0; i-- {
		candidates = append(candidates, FileMeta{fmt.Sprint(i), 2, int64(i)})
	}
	s.Scan(at, candidates)
	if got := s.Scan(at.Add(4*time.Second), candidates); len(got) != 5 || got[0].Name != "1" || got[4].Name != "5" {
		t.Fatal(got)
	}
}

func TestProgressAndRestoredPending(t *testing.T) {
	now := time.Unix(500, 0)
	clock := func() time.Time { return now }
	b := NewWithClock(clock)
	q := submit(t, b, "request", "person")
	other := submit(t, b, "next", "person")
	if !b.Begin(q.ID) || b.Confirm(q.ID, "") != nil {
		t.Fatal("failed to claim")
	}
	if _, e := b.Waiting(q.ID, "changed", "prompt"); e != ErrConflict {
		t.Fatal(e)
	}
	for _, kind := range []string{"blocked", ""} {
		if n, e := b.Waiting(q.ID, q.Session, "approval"); e != nil || n.Kind != kind {
			t.Fatal(n, e)
		}
	}
	for _, m := range []struct {
		minute int
		want   bool
	}{{1, false}, {3, true}, {4, false}, {10, true}, {20, true}, {30, true}, {40, true}, {50, true}, {60, false}} {
		now = time.Unix(500+int64(m.minute)*60, 0)
		n, e := b.Waiting(q.ID, q.Session, "")
		if e != nil || (n.Kind == "waiting") != m.want {
			t.Fatal(m, n, e)
		}
	}
	raw, e := b.Snapshot()
	if e != nil {
		t.Fatal(e)
	}
	restored, e := RestoreWithClock(raw, clock)
	if e != nil {
		t.Fatal(e)
	}
	if got := restored.Pending(); len(got) != 2 || got[1].ID != other.ID || got[1].Position != 2 {
		t.Fatal(got)
	}
	if e = restored.Complete(q.ID, "ok"); e != nil || restored.Pending()[0].Position != 1 {
		t.Fatal(e)
	}
	if !restored.Ready(other.ID) {
		t.Fatal("waiting did not advance")
	}
}
