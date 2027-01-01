package main

import (
	"encoding/json"
	"time"

	"wscompute/orca"
)

type backendSample struct {
	Agent, Text           string
	Engine, Handle, Retry string
	Again                 bool
	Frames                []orca.Frame
}

// Compare a single native sending receipt, including all fixed client
// calls and the resulting queue phase. The station tests separately cover
// the native directory format, authorization and cross-version snapshots.
func recovery(in backendSample) any {
	now := time.Unix(1700000000, 0)
	q := orca.NewWithClock(func() time.Time { return now })
	item, err := q.Submit("ws01", "ext-"+in.Agent, in.Agent, in.Text)
	if err != nil {
		panic(err)
	}
	var b orca.Backend
	var turn orca.Turn
	saved := orca.SavedRetry{Handle: in.Handle, RequestID: in.Retry}
	if turn.SetChatEngine(in.Engine) != nil || b.RestoreRetry(q, &orca.Fixture{}, item.ID, &turn, saved) != nil {
		panic("invalid synthetic receipt")
	}
	need, err := b.Next(q, item.ID, &turn, now)
	if err != nil || need.Next != "open" || need.Retry != in.Retry {
		panic("lost retry ID")
	}
	next, err := b.Step(q, now, item.ID, &turn, orca.Frame{Kind: "open", Retry: need.Retry})
	if err != nil {
		panic(err)
	}
	calls := []any{}
	for _, frame := range in.Frames {
		need, err = b.Next(q, item.ID, &turn, now)
		if err != nil || need.Delay != 0 || need.Next != next.Next || need.Next != frame.Kind {
			panic("unexpected recovery operation")
		}
		plan, err := orca.PlanForChat(item, need, "", "", in.Engine)
		if err != nil {
			panic(err)
		}
		calls = append(calls, []any{plan.Args[1 : len(plan.Args)-3], plan.TimeoutMS})
		frame.Handle, frame.Retry = need.Handle, need.Retry
		next, err = b.Step(q, now, item.ID, &turn, frame)
		if err != nil {
			panic(err)
		}
	}
	state, ok := q.Progress(item.ID)
	if !ok {
		state.Phase = "failed"
	}
	var before any
	if screen, ok := turn.SavedScreen(); ok {
		before = screen
	}
	return map[string]any{"calls": calls, "phase": state.Phase, "retry": state.RetryID, "before": before, "why": next.Reason, "delay": next.Delay}
}

// Supply one already-owned synthetic pane on both sides of the comparison.
// Only inert argument lists are recorded. No process or client is created.
func backend(in backendSample) any {
	now := time.Unix(1700000000, 0)
	q := orca.NewWithClock(func() time.Time { return now })
	item, err := q.Submit("ws01", "ext-"+in.Agent, in.Agent, in.Text)
	if err != nil {
		panic(err)
	}
	type fields = map[string]any
	list, err := json.Marshal(fields{"ok": true, "result": fields{"terminals": []fields{{
		"handle": "term_sample", "title": item.Sender,
	}}}})
	if err != nil {
		panic(err)
	}
	var b orca.Backend
	var turn orca.Turn
	var collected any
	calls, sleeps, submitted := []any{}, []int{}, []any{}
	start := func(retry string) orca.Transition {
		if v, err := b.Step(q, now, item.ID, &turn, orca.Frame{Kind: "open", Retry: retry}); err != nil || v.Next != "list" {
			panic("cannot open simulated session")
		}
		v, err := b.Step(q, now, item.ID, &turn, orca.Frame{Kind: "list", Envelope: list})
		if err != nil || v.Next != "before" {
			panic("cannot select simulated pane")
		}
		return v
	}
	next := start("")
	sent := false
	for _, frame := range in.Frames {
		need, err := b.Next(q, item.ID, &turn, now)
		if err != nil || need.Delay != 0 || need.Next != next.Next || frame.Kind != need.Next ||
			frame.Handle != "" || frame.Retry != "" || collected != nil {
			panic("unexpected synthetic operation")
		}
		frame.Handle, frame.Retry = need.Handle, need.Retry
		plan, err := orca.CLIPlanFor(item, need, "")
		if err != nil {
			panic(err)
		}
		// Compare the inner client's arguments, without the Go executable
		// label or the environment/JSON suffix added by its outer wrapper.
		calls = append(calls, []any{plan.Args[1 : len(plan.Args)-3], plan.TimeoutMS})
		step := b.Step
		if sent {
			step = b.StepCollect
		}
		next, err = step(q, now, item.ID, &turn, frame)
		if err != nil {
			panic(err)
		}
		if !sent {
			switch {
			case next.Reason != "":
				var retry any
				if next.Retry != "" {
					retry = next.Retry
				}
				submitted = append(submitted, fields{"ok": false, "why": next.Reason, "retry": retry})
				if in.Again && len(submitted) == 1 {
					// Dispatch backoff separates the two submit calls. It is
					// outside the Python backend's collection loop.
					now = now.Add(time.Duration(next.Delay) * time.Second)
					next = start(next.Retry)
				}
			case next.Next == "wait":
				before, ok := turn.SavedScreen()
				if !ok {
					panic("missing accepted prompt")
				}
				submitted = append(submitted, fields{"ok": true, "started": next.Signal == "started", "before": before})
				sent = true
			}
			continue
		}
		switch {
		case next.Next == "completed":
			reply, ok := q.PendingReply(item.ID)
			if !ok {
				panic("missing completed reply")
			}
			collected = fields{"ok": true, "text": reply.Text}
		case next.Reason != "" && next.Signal != "blocked":
			collected = fields{"ok": false, "why": next.Reason}
		case next.Delay > 0:
			sleeps = append(sleeps, next.Delay)
			now = now.Add(time.Duration(next.Delay) * time.Second)
		}
	}
	if len(submitted) == 0 || sent && collected == nil {
		panic("incomplete synthetic observation")
	}
	return fields{"submit": submitted, "collect": collected, "calls": calls, "sleeps": sleeps}
}
