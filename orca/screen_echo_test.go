package orca

import (
	"encoding/json"
	"strings"
	"testing"
)

// Keep the dependency pointing from the bridge to orca. The full Python
// comparison key is exercised by the station tests. Here the fake key has
// just one mapping so the boundaries of its use are visible.
func TestObservedEchoKey(t *testing.T) {
	for _, mode := range []string{"current", "collect", "v5", "v11", "collect-v11", "no-key", "wire", "held"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t)
			h.prepare()
			h.ok("send", agentSent, "wait")
			step := h.b.Step
			change := mode == "current" || mode == "collect" || mode == "held"
			switch mode {
			case "collect":
				step = h.b.StepCollect
			case "collect-v11":
				step = h.b.StepCollectV11
			case "v11":
				step = h.b.StepV11
			case "v5":
				step = h.b.StepV5
			}
			wait := Frame{Kind: "wait", Handle: "term_a", Envelope: json.RawMessage(`{"ok":true,"result":` + agentIdle + `}`)}
			if state, err := step(h.q, h.now, h.id, &h.turn, wait); err != nil || state.Next != "after" || state.EchoChanged {
				t.Fatal(state, err)
			}
			answer := "完成①项。"
			if mode == "held" {
				answer = "密码为合成示例"
			}
			after := Frame{Kind: "after", Handle: "term_a", Envelope: json.RawMessage(
				`{"ok":true,"result":{"terminal":{"tail":["› 进展","• ` + answer + `"]}}}`)}
			used := false
			if mode != "no-key" {
				after = after.WithEchoComparison(func(text string) string {
					used = true
					return strings.ReplaceAll(text, "进展", "进度")
				})
			}
			if mode == "wire" {
				raw, err := json.Marshal(after)
				after = Frame{}
				if err != nil || json.Unmarshal(raw, &after) != nil || after.echoKey != nil {
					t.Fatal("unexpected comparison data on the wire")
				}
			}
			state, err := step(h.q, h.now, h.id, &h.turn, after)
			if err != nil || state.Next != "completed" || state.EchoChanged != change || used != change {
				t.Fatal(state, err, used)
			}
			want := answer
			if mode == "held" {
				want = "（答复可能包含敏感信息，已暂缓投递）"
			} else if !change {
				want = "› 进展\n" + answer
			}
			if reply, ok := h.q.PendingReply(h.id); !ok || reply.Text != want {
				t.Fatal("unexpected extracted reply")
			}
			if raw, held := h.turn.ConsumeArchiveSource(); raw != "" || held != (mode == "held") {
				t.Fatal("unexpected archive or hold")
			}
		})
	}
}
