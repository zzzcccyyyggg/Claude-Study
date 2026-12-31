package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/orca"
)

type localOrcaTest struct {
	terminal      orca.Fixture
	calls         []string
	interrupts    []string
	retries       []string
	fail, command string
}

func (c *localOrcaTest) Call(ctx context.Context, p orca.Receipt, n orca.Transition, command string) (orca.Frame, error) {
	c.calls = append(c.calls, n.Next)
	if _, e := orca.CLIPlanFor(p, n, command); e != nil || ctx.Err() != nil {
		return orca.Frame{}, orca.ErrInvalid
	}
	if n.Next == "close" {
		c.terminal.Relaunch(p.Session, c.fail != "close")
		return orca.Frame{Kind: "close", Handle: n.Handle, Envelope: json.RawMessage(`{"ok":` + map[bool]string{true: "true", false: "false"}[c.fail != "close"] + "}")}, nil
	}
	if n.Next == "create" {
		c.command = command
	}
	if n.Next == "list" && p.ID == "" {
		p.ID, p.Text = "model", "check binding"
	}
	frame, e := c.terminal.Frame(time.Time{}, p, n, orca.AssistantInput{Answer: "已完成本轮测试"})
	if n.Next == "send" {
		c.retries = append(c.retries, n.Retry)
		switch c.fail {
		case "cancel":
			return orca.Frame{}, context.Canceled
		case "bad":
			frame.Envelope = json.RawMessage(`{"ok":false,"error":{"code":"bad_output"}}`)
		case "retry":
			frame.Envelope = json.RawMessage(`{"ok":false,"error":{"code":"cli_timeout","data":{"orchestrationRequestId":"receipt-7"}}}`)
		case "conflict":
			frame.Envelope = json.RawMessage(`{"ok":true,"result":{"send":{"accepted":true,"prompt":{"requestId":"other","stages":["turn_started"]}}}}`)
		}
	}
	if n.Next == "list" && c.fail == "rename" {
		frame.Envelope = json.RawMessage(strings.ReplaceAll(string(frame.Envelope), "ext-claude", "ext-claude-2"))
	}
	if n.Next == "list" && c.fail == "same-title" {
		frame.Envelope = json.RawMessage(`{"ok":true,"result":{"terminals":[{"title":"ext-claude","handle":"term_unowned"}]}}`)
	}
	if c.fail == "missing" || c.fail == "old" {
		if n.Next == "list" {
			frame.Envelope = json.RawMessage(`{"ok":true,"result":{"terminals":[{"handle":"term_existing","title":"ext-claude","connected":false}]}}`)
		}
		if n.Next == "create" {
			frame.Envelope = json.RawMessage(`{"ok":true,"result":{}}`)
			if c.fail == "old" {
				frame.Envelope = json.RawMessage(`{"ok":true,"result":{"handle":"term_existing"}}`)
			}
		}
	}
	if n.Next == "after" && c.fail == "wrong-pane" {
		frame.Envelope = json.RawMessage(`{"ok":true,"result":{"terminal":{"handle":"term_wrong","tail":["不应出现"]}}}`)
	}
	return frame, e
}

func (c *localOrcaTest) Interrupt(ctx context.Context, p orca.Receipt, handle string) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	c.interrupts = append(c.interrupts, handle)
	return c.fail != "interrupt", nil
}

func localOrcaFlow(t *testing.T) (*collectionFlow, *localOrcaTest, string) {
	t.Helper()
	f := collectionStart(t, false)
	f.z.history = nil
	c := new(localOrcaTest)
	if err := f.z.bindOrcaAt(t.Context(), c, ""); err != nil {
		t.Fatal(err)
	}
	id := f.send(assistMessage("first", "处理这条消息"), "forward")["id"].(string)
	return f, c, id
}

func TestLocalOrcaBoundQueue(t *testing.T) {
	f, c, id := localOrcaFlow(t)
	c.fail = "same-title"
	f.reject(assistCommand(id, "伪造"))
	f.reject(zoneInput{Op: "assistant", ID: id, Assistant: &assistantInput{UseResult: true}})
	f.reject(zoneInput{Op: "act", ID: id, Answer: "伪造"})
	f.reject(zoneInput{Op: "backend", ID: id, Backend: &orca.Frame{Kind: "open"}})
	f.reject(zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{Dispatch: true, Collect: []bridgeCollection{{ID: id}}}})
	f.reject(zoneInput{Op: "checkpoint"})
	f.z.allocation++
	f.reject(assistCommand(id, ""))
	f.z.allocation--
	if len(c.calls) > 0 {
		t.Fatal(c.calls)
	}
	out := f.send(assistCommand(id, ""), "assistant")
	if out["next"] != "wait" || out["transport"] != "orca" || out["handle"] == "term_unowned" || !slices.Equal(c.calls, []string{"list", "create", "before", "idle", "send"}) {
		t.Fatal(out, c.calls)
	}
	st := f.send(zoneInput{Op: "assistant-status", Mode: "collect"}, "assistant-status")["items"].([]row)[0]
	if st["handle"] != out["handle"] || st["synthetic"] != false || st["transport"] != "orca" {
		t.Fatal(st)
	}
	second := f.send(assistMessage("second", "下一条"), "forward")["id"].(string)
	f.reject(assistCommand(second, ""))
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	f.reject(assistCommand(id, ""))
	if len(c.calls) != 5 {
		t.Fatal(c.calls)
	}
}

func TestLocalOrcaInterruptsLiveTerminal(t *testing.T) {
	f, c, id := localOrcaFlow(t)
	start := f.send(assistCommand(id, ""), "assistant")
	if start["next"] != "wait" {
		t.Fatal(start)
	}
	f.send(assistMessage("queued", "稍后处理"), "forward")
	stop := f.send(assistMessage("stop", "/停"), "reply")
	if len(c.interrupts) != 1 || c.interrupts[0] != start["handle"] ||
		!strings.Contains(stop["text"].(string), "已发中断") {
		t.Fatal(stop, c.interrupts)
	}
	if c.fail = "interrupt"; strings.Contains(f.send(assistMessage("again", "/停"), "reply")["text"].(string), "已发中断") {
		t.Fatal("failed interrupt was reported as accepted")
	}
}

func TestLocalOrcaModelChange(t *testing.T) {
	for _, fail := range []string{"", "close"} {
		f, c, id := localOrcaFlow(t)
		a := f.send(assistCommand(id, ""), "assistant")
		c.fail = fail
		if o := f.send(assistCommand(id, ""), "assistant"); o["next"] != "completed" {
			t.Fatal(o)
		}
		change := f.send(assistMessage("choose", "/模型 Demo-A HIGH"), "reply")
		if c.calls[len(c.calls)-1] != "close" || strings.Contains(change["text"].(string), "没关掉") != (fail == "close") {
			t.Fatal(c.calls, change)
		}
		if fail == "close" {
			count := len(c.calls)
			repeat := f.send(assistMessage("again", "/模型 Demo-A HIGH"), "reply")
			if strings.Contains(repeat["text"].(string), "已关掉") || len(c.calls) != count {
				t.Fatal(repeat)
			}
		}
		second := f.send(assistMessage("next", "第二次"), "forward")["id"].(string)
		b := f.send(assistCommand(second, ""), "assistant")
		if a["handle"] == b["handle"] || b["next"] != "wait" || c.command != "claude --model demo-a --effort high" {
			t.Fatal(a, b, c.command)
		}
	}
}

func TestLocalOrcaUncertainSend(t *testing.T) {
	for _, mode := range []string{"cancel", "bad"} {
		f, c, id := localOrcaFlow(t)
		c.fail = mode
		r := f.send(assistCommand(id, ""), "assistant")
		if r["next"] != "failed" || r["reason"] != "send-uncertain" {
			t.Fatal(r)
		}
		f.reject(assistCommand(id, ""))
		f.send(zoneInput{Op: "advance", Seconds: 60}, "flushed")
		f.send(assistCommand("", ""), "assistant")
		if len(c.retries) != 1 || f.z.hasReady("ext-claude") {
			t.Fatal(c.retries)
		}
		if o := f.send(zoneInput{Op: "dispatch-peek"}, "outbox"); !strings.Contains(o["parts"].([]string)[0], "无法确认") {
			t.Fatal(o)
		}
	}
}

func TestLocalOrcaRetryWithReceipt(t *testing.T) {
	for _, mode := range []string{"", "conflict"} {
		f, c, id := localOrcaFlow(t)
		c.fail = "retry"
		r := f.send(assistCommand(id, ""), "assistant")
		if r["next"] != "open" || r["delay"] != 10 {
			t.Fatal(r)
		}
		f.reject(assistCommand(id, ""))
		f.send(zoneInput{Op: "advance", Seconds: 10}, "flushed")
		c.fail = mode
		rows := f.send(assistCommand("", ""), "assistant")["items"].([]row)
		if len(rows) != 1 || !slices.Equal(c.retries, []string{"", "receipt-7"}) {
			t.Fatal(rows, c.retries)
		}
		if mode == "" && rows[0]["next"] != "wait" || mode == "conflict" && rows[0]["reason"] != "send-uncertain" {
			t.Fatal(rows)
		}
	}
}

func TestLocalOrcaRenamedPane(t *testing.T) {
	for _, resubmit := range []bool{false, true} {
		f, c, id := localOrcaFlow(t)
		f.send(assistCommand(id, ""), "assistant")
		f.send(assistCommand(id, ""), "assistant")
		c.fail = "rename"
		if resubmit {
			next := f.send(assistMessage("next", "下一条"), "forward")["id"].(string)
			if o := f.send(assistCommand(next, ""), "assistant"); o["reason"] != "no-terminal" {
				t.Fatal(o)
			}
		}
		f.send(assistMessage("choose", "/模型 Demo-A HIGH"), "reply")
		if slices.Contains(c.calls, "close") || len(c.retries) != 1 {
			t.Fatal(c.calls)
		}
	}
}

func TestLocalOrcaNeverAdoptsUnknownPane(t *testing.T) {
	for _, mode := range []string{"missing", "old"} {
		f, c, id := localOrcaFlow(t)
		c.fail = mode
		r := f.send(assistCommand(id, ""), "assistant")
		if r["next"] != "failed" || r["reason"] != "launch-failed" {
			t.Fatal(r)
		}
		f.reject(assistCommand(id, ""))
		f.send(assistCommand("", ""), "assistant")
		if !slices.Equal(c.calls, []string{"list", "create"}) {
			t.Fatal(c.calls)
		}
	}
}

func TestLocalOrcaWrongScreen(t *testing.T) {
	f, c, id := localOrcaFlow(t)
	f.send(assistCommand(id, ""), "assistant")
	c.fail = "wrong-pane"
	r := f.send(assistCommand(id, ""), "assistant")
	if r["next"] != "after" || r["incomplete"] != true {
		t.Fatal(r)
	}
	c.fail = ""
	r = f.send(assistCommand(id, ""), "assistant")
	if r["next"] != "completed" || !slices.Equal(r["steps"].([]string), []string{"after"}) || len(c.retries) != 1 {
		t.Fatal(r)
	}
}
