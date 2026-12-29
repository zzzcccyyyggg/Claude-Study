package orca

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

type fixtureLoop struct {
	now     time.Time
	backend Backend
	source  Fixture
	queue   *Bridge
	trace   []string
}

func newFixtureLoop() *fixtureLoop {
	x := &fixtureLoop{now: time.Unix(1800, 0)}
	x.queue = NewWithClock(func() time.Time { return x.now })
	return x
}

func (x *fixtureLoop) submit(t *testing.T, workspace, agent, text string) Receipt {
	t.Helper()
	r, e := x.queue.Submit(workspace, "相同标题", agent, text)
	if e != nil {
		t.Fatal(e)
	}
	return r
}

// Always drive the real queue and parser. Do not bypass confirmation or
// complete a request directly in the fixture tests.
func (x *fixtureLoop) steps(t *testing.T, r Receipt, turn *Turn, s AssistantInput, phases ...string) Transition {
	t.Helper()
	var next Transition
	for _, phase := range phases {
		need, err := x.backend.Next(x.queue, r.ID, turn, x.now)
		if err != nil || need.Next != phase || need.Delay != 0 {
			t.Fatalf("want %s, got %+v (%v)", phase, need, err)
		}
		obs, err := x.source.Frame(x.now, r, need, s)
		if err != nil || obs.Kind != phase {
			t.Fatalf("frame %s: %+v, %v", phase, obs, err)
		}
		raw, _ := json.Marshal(obs)
		x.trace = append(x.trace, string(raw))
		next, err = x.backend.Step(x.queue, x.now, r.ID, turn, obs)
		if err != nil {
			t.Fatalf("step %s: %v", phase, err)
		}
	}
	return next
}

func (x *fixtureLoop) start(t *testing.T, r Receipt, turn *Turn, create bool) string {
	t.Helper()
	stages := []string{"open", "list"}
	if create {
		stages = append(stages, "create")
	}
	stages = append(stages, "before", "idle", "send")
	got := x.steps(t, r, turn, AssistantInput{}, stages...)
	if got.Next != "wait" || got.Signal != "started" || !terminalID.MatchString(got.Handle) {
		t.Fatal(got)
	}
	return got.Handle
}

func (x *fixtureLoop) finish(t *testing.T, r Receipt, turn *Turn, answer, expected string) {
	t.Helper()
	got := x.steps(t, r, turn, AssistantInput{Answer: answer}, "wait", "after")
	reply, ok := x.queue.PendingReply(r.ID)
	if got.Next != "completed" || !ok || reply.Kind != "answer" || reply.Session != r.Session || reply.Text != expected {
		t.Fatal(got, reply, ok)
	}
}

func TestFixtureMultiTargetReplay(t *testing.T) {
	run := func() []string {
		x := newFixtureLoop()
		a := x.submit(t, "区甲", "codex", "你好\n进度")
		b := x.submit(t, "区乙", "codex", "你好")
		c := x.submit(t, "区甲", "claude", "你好")
		d := x.submit(t, "区甲", "codex", "你好\n进度")
		var ta, tb, tc, td Turn
		if _, err := x.backend.Next(x.queue, d.ID, &td, x.now); err != ErrNotReady {
			t.Fatal(err)
		}
		ha := x.start(t, a, &ta, true)
		hb := x.start(t, b, &tb, true)
		hc := x.start(t, c, &tc, true)
		if ha == hb || ha == hc || hb == hc {
			t.Fatal(ha, hb, hc)
		}
		// A valid terminal from a different conversation is never usable.
		if _, e := x.source.Frame(x.now, c, Transition{Next: "after", Handle: ha}, AssistantInput{Answer: "错位"}); e != ErrConflict {
			t.Fatal(e)
		}
		other := a
		other.Workspace = b.Workspace
		if _, e := x.source.Frame(x.now, other, Transition{Next: "list"}, AssistantInput{}); e != ErrConflict {
			t.Fatal(e)
		}
		x.finish(t, b, &tb, "你好，乙", "你好，乙")
		x.finish(t, c, &tc, "甲的另一种答复\r\n  第二行", "甲的另一种答复\n  第二行")
		x.finish(t, a, &ta, "你好，甲\n\n后续", "你好，甲\n\n后续")
		if h := x.start(t, d, &td, false); h != ha {
			t.Fatal(h, ha)
		}
		x.finish(t, d, &td, "你好，甲\n\n后续", "你好，甲\n\n后续")
		return x.trace
	}
	if !slices.Equal(run(), run()) {
		t.Fatal("replay changed frames")
	}
}

func TestFixtureWaitingAndReview(t *testing.T) {
	x := newFixtureLoop()
	r := x.submit(t, "区甲", "claude", "观察状态")
	var turn Turn
	h := x.start(t, r, &turn, true)
	x.now = x.now.Add(3 * time.Minute)
	for i, s := range []AssistantInput{{}, {Busy: true}, {Answer: " \n"}} {
		got := x.steps(t, r, &turn, s, "wait")
		if got.Next != "wait" || i == 0 && got.Signal != "waiting" || i != 0 && got.Signal != "" {
			t.Fatal(i, got)
		}
	}
	if _, e := x.source.Frame(x.now, r, Transition{Next: "after", Handle: h}, AssistantInput{}); e != ErrNotReady {
		t.Fatal(e)
	}
	blocked := AssistantInput{Blocked: "agent-approval-prompt"}
	got := x.steps(t, r, &turn, blocked, "wait")
	if got.Next != "wait" || got.Signal != "blocked" || got.Reason != blocked.Blocked || got.Delay != 10 {
		t.Fatal(got)
	}
	need, e := x.backend.Next(x.queue, r.ID, &turn, x.now)
	if e != nil || need.Delay != 10 {
		t.Fatal(need, e)
	}
	if _, e = x.source.Frame(x.now, r, need, blocked); e != ErrNotReady {
		t.Fatal(e)
	}
	x.now = x.now.Add(10 * time.Second)
	got = x.steps(t, r, &turn, blocked, "wait")
	if got.Signal != "" || got.Delay != 10 {
		t.Fatal(got)
	}
	x.now = x.now.Add(10 * time.Second)
	got = x.steps(t, r, &turn, AssistantInput{Answer: "Do you want to proceed?"}, "wait", "after")
	if _, ok := x.queue.Peek(); ok || got.Next != "wait" || got.Reason != "agent-interactive-prompt" {
		t.Fatal(got, ok)
	}
	x.now = x.now.Add(10 * time.Second)
	x.finish(t, r, &turn, "密码为「测试样例」", "（答复可能包含敏感信息，已暂缓投递）")
}

func TestFixtureRelaunch(t *testing.T) {
	for _, closed := range []bool{true, false} {
		x := newFixtureLoop()
		r := x.submit(t, "区甲", "codex", "第一轮")
		var first, second Turn
		h := x.start(t, r, &first, true)
		x.finish(t, r, &first, "完成", "完成")
		notice := x.backend.Relaunch(r.Session, closed)
		x.source.Relaunch(r.Session, closed)
		if closed && notice != "ok" || !closed && notice != "close-failed" {
			t.Fatal(notice)
		}
		r = x.submit(t, "区甲", "codex", "第二轮")
		frame, err := x.source.Frame(x.now, r, Transition{Next: "list"}, AssistantInput{})
		live := DecodeEnvelope("list", frame.Envelope).Terminals
		if err != nil || closed && len(live) != 0 || !closed && (len(live) != 1 || live[0].Handle != h || !live[0].Connected || live[0].Title != r.Sender) {
			t.Fatal(live, err)
		}
		if got := x.steps(t, r, &second, AssistantInput{}, "open", "list"); got.Next != "create" {
			t.Fatal(got)
		}
		// A successful create can omit its handle. The relist sees exactly
		// one new ID, including when the previous ID is still connected.
		if got, e := x.backend.Step(x.queue, x.now, r.ID, &second, Frame{Kind: "create", Envelope: json.RawMessage(`{"ok":true,"result":{}}`)}); e != nil || got.Next != "relist" {
			t.Fatal(got, e)
		}
		got := x.steps(t, r, &second, AssistantInput{}, "relist", "before", "idle", "send")
		if got.Handle == h || got.Next != "wait" {
			t.Fatal(got, h)
		}
		if _, err := x.source.Frame(x.now, r, Transition{Next: "wait", Handle: h}, AssistantInput{}); err != ErrConflict {
			t.Fatal(err)
		}
		x.finish(t, r, &second, "已换代", "已换代")
	}
}

func TestFixtureRetryProbe(t *testing.T) {
	x := newFixtureLoop()
	r := x.submit(t, "区甲", "claude", "任务")
	var turn Turn
	sent := x.steps(t, r, &turn, AssistantInput{}, "open", "list", "create", "before", "idle")
	manual := func(kind, body, want string) Transition {
		t.Helper()
		next, e := x.backend.Step(x.queue, x.now, r.ID, &turn, Frame{Kind: kind, Handle: sent.Handle, Envelope: json.RawMessage(body)})
		if e != nil || next.Next != want {
			t.Fatal(next, e)
		}
		return next
	}
	retry := manual("send", `{"ok":true,"result":{"send":{"accepted":true,"prompt":{"requestId":"编号甲","stages":[]}}}}`, "open")
	if retry.Retry != "编号甲" || retry.Delay != 10 {
		t.Fatal(retry)
	}
	x.now = x.now.Add(10 * time.Second)
	got := x.steps(t, r, &turn, AssistantInput{}, "open", "list", "before", "send")
	if got.Next != "wait" || got.Handle != sent.Handle {
		t.Fatal(got)
	}
	var frame Frame
	if e := json.Unmarshal([]byte(x.trace[len(x.trace)-1]), &frame); e != nil || frame.Retry != retry.Retry || DecodeEnvelope("send", frame.Envelope).RequestID != retry.Retry {
		t.Fatal(frame, e)
	}
	manual("wait", `{"ok":false,"error":{"code":"connection_closed"}}`, "probe")
	if got := x.steps(t, r, &turn, AssistantInput{}, "probe"); got.Next != "wait" {
		t.Fatal(got)
	}
	x.finish(t, r, &turn, "已恢复", "已恢复")
}

func TestFixtureValidateBeforeMutation(t *testing.T) {
	x := newFixtureLoop()
	r := x.submit(t, "区甲", "claude", "提问")
	for i, s := range []AssistantInput{
		{Blocked: " bad "}, {Blocked: "agent-approval-prompt", Busy: true}, {Blocked: strings.Repeat("a", 65)},
		{Answer: "答复", Busy: true}, {Answer: "答复", Blocked: "busy"}, {Answer: "\x00"}, {Answer: "\xff"},
		{Answer: strings.Repeat("<", textLimit)}, {Answer: strings.Repeat("\n", textLimit)},
	} {
		if s.Validate() != ErrInvalid {
			t.Fatal(i)
		}
		if _, err := x.source.Frame(x.now, r, Transition{Next: "create"}, s); err != ErrInvalid {
			t.Fatal(i, err)
		}
	}
	if x.source.serial != 0 || x.source.panes != nil {
		t.Fatal("invalid input created a terminal")
	}
}
