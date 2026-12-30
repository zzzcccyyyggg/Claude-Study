package orca

import (
	"bytes"
	"testing"
	"time"
)

// Use the same terminal list, synthetic screen and observation parser used
// by the regular event loop. Only the post-submit entry point differs.
func (x *fixtureLoop) observeCollect(t *testing.T, r Receipt, turn *Turn, a AssistantInput, phases ...string) Transition {
	t.Helper()
	var result Transition
	for _, phase := range phases {
		n, err := x.backend.Next(x.queue, r.ID, turn, x.now)
		if err != nil || n.Next != phase || n.Delay != 0 {
			t.Fatalf("want %s, got %+v (%v)", phase, n, err)
		}
		f, err := x.source.Frame(x.now, r, n, a)
		if err != nil {
			t.Fatal(err)
		}
		result, err = x.backend.StepCollect(x.queue, x.now, r.ID, turn, f)
		if err != nil {
			t.Fatalf("collect %s: %v", phase, err)
		}
	}
	return result
}

func TestCollectUsesObservationTime(t *testing.T) {
	x := newFixtureLoop()
	r := x.submit(t, "区甲", "codex", "观察进度")
	var turn Turn
	if _, e := x.backend.StepCollect(x.queue, x.now, r.ID, &turn, Frame{Kind: "open"}); e != ErrNotReady || !x.queue.Ready(r.ID) {
		t.Fatal("collection must not submit", e)
	}
	h := x.start(t, r, &turn, true)
	sent := x.now
	first := Frame{Kind: "wait", Handle: h + "-other", Envelope: []byte("{}")}
	if _, e := x.backend.StepCollect(x.queue, x.now, r.ID, &turn, first); e != ErrConflict {
		t.Fatal("wrong handle", e)
	}

	start := sent.Add(3 * time.Minute)
	x.now = start
	if next := x.observeCollect(t, r, &turn, AssistantInput{Busy: true}, "wait"); next.Signal != "waiting" {
		t.Fatal("progress should use submission time", next)
	}
	empty := AssistantInput{Wait: "empty"}
	for i := 0; i < 10; i++ {
		x.now = start.Add(time.Duration(i) * 3 * time.Second)
		next := x.observeCollect(t, r, &turn, empty, "wait", "after")
		if next.Next != "wait" || next.Delay != 3 {
			t.Fatal(i, next)
		}
		x.now = x.now.Add(3*time.Second - time.Nanosecond)
		first.Handle = h
		if _, e := x.backend.StepCollect(x.queue, x.now, r.ID, &turn, first); e != ErrNotReady {
			t.Fatal("early read advanced the clock", e)
		}
	}
	x.now = start.Add(30 * time.Second)
	if next := x.observeCollect(t, r, &turn, empty, "wait", "after"); next.Next != "completed" {
		t.Fatal(next)
	}
	if a, ok := x.queue.PendingReply(r.ID); !ok || a.Text != "" || a.RequestID != r.ID {
		t.Fatal(a, ok)
	}
	if _, e := x.backend.StepCollect(x.queue, x.now, r.ID, &turn, first); e != ErrNotReady {
		t.Fatal("completed receipt accepted twice", e)
	}
}

func TestCollectKeepsAttemptAcrossBusyAndProbe(t *testing.T) {
	x := newFixtureLoop()
	r := x.submit(t, "区甲", "claude", "先等待")
	var turn Turn
	x.start(t, r, &turn, true)
	start := x.now.Add(4 * time.Minute)
	x.now = start
	block := AssistantInput{Blocked: "agent-approval-prompt"}
	if got := x.observeCollect(t, r, &turn, block, "wait"); got.Delay != 10 || got.Signal != "blocked" {
		t.Fatal(got)
	}
	x.now = start.Add(10 * time.Second)
	if got := x.observeCollect(t, r, &turn, block, "wait"); got.Delay != 10 || got.Signal != "" {
		t.Fatal(got)
	}
	x.now = start.Add(20 * time.Second)
	if got := x.observeCollect(t, r, &turn, AssistantInput{Wait: "timeout"}, "wait"); got.Signal != "waiting" || got.Delay != 0 {
		t.Fatal(got)
	}
	x.now = start.Add(25 * time.Second)
	if got := x.observeCollect(t, r, &turn, AssistantInput{Wait: "probe"}, "wait", "probe"); got.Next != "wait" || got.Delay != 0 {
		t.Fatal(got)
	}
	x.now = start.Add(30 * time.Second)
	if got := x.observeCollect(t, r, &turn, AssistantInput{Wait: "empty"}, "wait", "after"); got.Next != "completed" {
		t.Fatal(got)
	}
}

func TestCollectRestartsAfterFailedProbeAndRead(t *testing.T) {
	x := newFixtureLoop()
	r := x.submit(t, "区甲", "codex", "检查")
	var turn Turn
	handle := x.start(t, r, &turn, true)
	x.observeCollect(t, r, &turn, AssistantInput{Busy: true}, "wait")
	x.now = x.now.Add(time.Minute)
	got := x.observeCollect(t, r, &turn, AssistantInput{Wait: "unreachable"}, "wait", "probe")
	if got.Next != "wait" || got.Delay != 10 || got.Reason != "unreachable" || got.Handle != handle {
		t.Fatal(got)
	}
	x.now = x.now.Add(9 * time.Second)
	if _, err := x.backend.StepCollect(x.queue, x.now, r.ID, &turn, Frame{Kind: "wait", Handle: handle, Envelope: []byte("{}")}); err != ErrNotReady {
		t.Fatal("early retry", err)
	}
	x.now = x.now.Add(time.Second)
	empty := AssistantInput{Wait: "empty"}
	if got = x.observeCollect(t, r, &turn, empty, "wait", "after"); got.Next != "wait" || got.Delay != 3 {
		t.Fatal("stale attempt completed early", got)
	}
	x.now = x.now.Add(31 * time.Second)
	x.observeCollect(t, r, &turn, empty, "wait")
	got, err := x.backend.StepCollect(x.queue, x.now, r.ID, &turn, Frame{Kind: "after", Handle: handle, Envelope: []byte("{}")})
	if err != nil || got.Delay != 30 || got.Reason != "unreachable" {
		t.Fatal(got, err)
	}
	x.now = x.now.Add(30 * time.Second)
	if got = x.observeCollect(t, r, &turn, empty, "wait", "after"); got.Next != "wait" || got.Delay != 3 {
		t.Fatal("failed read did not reset the attempt", got)
	}
	x.now = x.now.Add(3 * time.Second)
	if got = x.observeCollect(t, r, &turn, AssistantInput{Answer: "答复已到"}, "wait", "after"); got.Next != "completed" {
		t.Fatal("a nonempty answer need not wait for 30 seconds", got)
	}
	if reply, ok := x.queue.PendingReply(r.ID); !ok || reply.Text != "答复已到" || reply.Session != r.Session {
		t.Fatal(reply, ok)
	}
}

func TestCollectReconnectResetsAttemptNotices(t *testing.T) {
	for _, mode := range []string{"collect", "old-step"} {
		t.Run(mode, func(t *testing.T) {
			x := newFixtureLoop()
			r := x.submit(t, "区甲", "codex", "等待结果")
			var turn Turn
			handle := x.start(t, r, &turn, true)
			observe := x.observeCollect
			if mode == "old-step" {
				observe = x.steps
			}
			// Saturate the original reminder count, then block and lose
			// contact without an intervening successful busy observation.
			x.now = x.now.Add(61 * time.Minute)
			busy := AssistantInput{Busy: true}
			block := AssistantInput{Blocked: "agent-approval-prompt"}
			if got := observe(t, r, &turn, busy, "wait"); got.Signal != "waiting" {
				t.Fatal(got)
			}
			if got := observe(t, r, &turn, block, "wait"); got.Signal != "blocked" {
				t.Fatal(got)
			}
			x.now = x.now.Add(10 * time.Second)
			if got := observe(t, r, &turn, AssistantInput{Wait: "unreachable"}, "wait", "probe"); got.Delay != 10 || got.Reason != "unreachable" {
				t.Fatal(got)
			}
			snap, err := x.queue.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			frame := Frame{Kind: "wait", Handle: handle, Envelope: []byte("{}")}
			if _, err := x.backend.StepCollect(x.queue, x.now, r.ID, &turn, frame); err != ErrNotReady {
				t.Fatal("before retry", err)
			}
			x.now = x.now.Add(10 * time.Second)
			frame.Handle += "-wrong"
			if _, err := x.backend.StepCollect(x.queue, x.now, r.ID, &turn, frame); err != ErrConflict {
				t.Fatal("wrong handle", err)
			}
			if after, err := x.queue.Snapshot(); err != nil || !bytes.Equal(snap, after) {
				t.Fatal("invalid retries cleared the reminders", err)
			}
			wantBlock, wantWait := "blocked", "waiting"
			if mode == "old-step" {
				wantBlock, wantWait = "", ""
			}
			if got := observe(t, r, &turn, block, "wait"); got.Signal != wantBlock || got.Delay != 10 {
				t.Fatal("reconnected prompt", got)
			}
			x.now = x.now.Add(10 * time.Second)
			if got := observe(t, r, &turn, block, "wait"); got.Signal != "" {
				t.Fatal("duplicate prompt", got)
			}
			x.now = x.now.Add(10 * time.Second)
			if got := observe(t, r, &turn, busy, "wait"); got.Signal != wantWait {
				t.Fatal("reconnected reminder did not use original sentAt", got)
			}
			if got := observe(t, r, &turn, busy, "wait"); got.Signal != "" {
				t.Fatal("duplicate reminder", got)
			}
		})
	}
}

func TestCollectTimingReplayAndNativeRestore(t *testing.T) {
	replay := func() (*fixtureLoop, Receipt, *Turn) {
		x := newFixtureLoop()
		r := x.submit(t, "区甲", "claude", "问题")
		turn := new(Turn)
		x.start(t, r, turn, true)
		x.now = x.now.Add(time.Minute)
		x.observeCollect(t, r, turn, AssistantInput{Busy: true}, "wait")
		x.now = x.now.Add(29 * time.Second)
		empty := AssistantInput{Wait: "empty"}
		x.observeCollect(t, r, turn, empty, "wait")
		x.now = x.now.Add(2 * time.Second)
		if got := x.observeCollect(t, r, turn, empty, "after"); got.Delay != 3 {
			t.Fatal("the screen read must use the earlier idle observation", got)
		}
		return x, r, turn
	}
	x, r, turn := replay()
	before, ok := turn.SavedScreen()
	if !ok {
		t.Fatal("missing native before")
	}
	y, ry, ty := replay()
	y.now = y.now.Add(3 * time.Second)
	empty := AssistantInput{Wait: "empty"}
	if got := y.observeCollect(t, ry, ty, empty, "wait", "after"); got.Next != "completed" {
		t.Fatal("replay lost elapsed time", got)
	}

	native := newFixtureLoop()
	rn := native.submit(t, r.Workspace, r.Agent, r.Text)
	native.now = x.now.Add(2 * time.Minute)
	var restored Turn
	if e := native.backend.RestoreAccepted(native.queue, &native.source, rn.ID, &restored, before, turn.submitted); e != nil {
		t.Fatal(e)
	}
	if got := native.observeCollect(t, rn, &restored, empty, "wait", "after"); got.Next != "wait" || got.Delay != 3 || got.Handle != before.Handle {
		t.Fatal("native import inherited an observation clock", got)
	}
	native.now = native.now.Add(3 * time.Second)
	if got := native.observeCollect(t, rn, &restored, AssistantInput{Busy: true}, "wait"); got.Signal != "waiting" {
		t.Fatal("native import lost sentAt", got)
	}
}

func TestCollectDoesNotChangeRecordedStepTiming(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		x := newFixtureLoop()
		r := x.submit(t, "区甲", "codex", "原记录")
		var turn Turn
		x.start(t, r, &turn, true)
		x.now = x.now.Add(time.Minute)
		next := x.backend.Step
		if legacy {
			next = x.backend.StepV5
		}
		var got Transition
		for _, kind := range []string{"wait", "after"} {
			need, e := x.backend.Next(x.queue, r.ID, &turn, x.now)
			if e != nil || need.Next != kind {
				t.Fatal(need, e)
			}
			f, e := x.source.Frame(x.now, r, need, AssistantInput{Wait: "empty"})
			if e != nil {
				t.Fatal(e)
			}
			got, e = next(x.queue, x.now, r.ID, &turn, f)
			if e != nil {
				t.Fatal(e)
			}
		}
		if got.Next != "completed" {
			t.Fatal(legacy, got)
		}
	}
}
