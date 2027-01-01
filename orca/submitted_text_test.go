package orca

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSubmittedTextUsesTerminalPayload(t *testing.T) {
	for _, tc := range []struct{ agent, queued, sent string }{
		{"codex", "核对 @data/transfer/in/合成表.txt", "核对 data/transfer/in/合成表.txt"},
		{"codex", "核对 @表格/一.txt\n再看 @表格/二.txt", "核对 表格/一.txt\n再看 表格/二.txt"},
		{"codex", "通知 @演示", "通知 @演示 "},
		{"claude", "核对 @data/transfer/in/合成表.txt", "核对 @data/transfer/in/合成表.txt"},
	} {
		t.Run(tc.agent+tc.queued, func(t *testing.T) {
			x := newFixtureLoop()
			r := x.submit(t, "ws01", tc.agent, tc.queued)
			var turn Turn
			handle := x.start(t, r, &turn, true)
			saved, ok := turn.SavedScreen()
			if !ok || saved.Text != tc.sent || x.queue.Pending()[0].Text != tc.queued {
				t.Errorf("wrong saved question %q, queue %q", saved.Text, x.queue.Pending()[0].Text)
			}
			x.steps(t, r, &turn, AssistantInput{Answer: "收到"}, "wait")
			prompt, marker := "› ", "• "
			if tc.agent == "claude" {
				prompt, marker = "❯ ", "● "
			}
			lines := strings.Split(prompt+tc.sent, "\n")
			lines = append(lines, marker+"只有这句答复")
			raw, err := json.Marshal(cliFields{"ok": true, "result": cliFields{"terminal": cliFields{"handle": handle, "tail": lines}}})
			if err != nil {
				t.Fatal(err)
			}
			got, err := x.backend.Step(x.queue, x.now, r.ID, &turn, Frame{Kind: "after", Handle: handle, Envelope: raw})
			reply, found := x.queue.PendingReply(r.ID)
			if err != nil || got.Next != "completed" || !found || reply.Text != "只有这句答复" {
				t.Fatal(got, err, reply)
			}
		})
	}
}

func TestRestoredSubmittedTextPinned(t *testing.T) {
	const queued = "核对 @data/transfer/in/合成表.txt"
	for _, text := range []string{queued, "核对 data/transfer/in/合成表.txt"} {
		x := newFixtureLoop()
		r := x.submit(t, "ws01", "codex", queued)
		var turn Turn
		saved := SavedScreen{Handle: "term_sample", Lines: []string{"90% context left"}, Text: text}
		if err := x.backend.RestoreAccepted(x.queue, &x.source, r.ID, &turn, saved, x.now.Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
		got, ok := turn.SavedScreen()
		if !ok || got.Text != text || x.queue.Pending()[0].Text != queued {
			t.Fatal(got)
		}
		next, err := x.backend.Next(x.queue, r.ID, &turn, x.now)
		projected, anchor, projectErr := turn.ScreenInput(r, next)
		if err != nil || projectErr != nil || projected.Text != text || anchor != promptAnchor(text) {
			t.Fatal(projected, anchor, err, projectErr)
		}
		x.finish(t, projected, &turn, "正确答复", "正确答复")
	}
}

func TestSubmittedTextBindingAndHistory(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		x := newFixtureLoop()
		x.backend.SetLegacySubmittedText(legacy)
		r := x.submit(t, "ws01", "codex", "核对 @合成/表格.txt")
		var turn Turn
		x.start(t, r, &turn, true)
		want := "核对 合成/表格.txt"
		if legacy {
			want = r.Text
		}
		before, ok := turn.SavedScreen()
		if !ok || before.Text != want || x.queue.Pending()[0].Text != r.Text {
			t.Fatal(legacy, before)
		}
		next, err := x.backend.Next(x.queue, r.ID, &turn, x.now)
		if err != nil {
			t.Fatal(err)
		}
		for _, alter := range []func(*Receipt, *Transition){
			func(p *Receipt, n *Transition) { p.ID += "0" },
			func(p *Receipt, n *Transition) { p.Session += "0" },
			func(p *Receipt, n *Transition) { p.Workspace += "0" },
			func(p *Receipt, n *Transition) { p.Sender += "0" },
			func(p *Receipt, n *Transition) { p.Agent = "claude" },
			func(p *Receipt, n *Transition) { n.Handle += "0" },
			func(p *Receipt, n *Transition) { n.Next = "after" },
		} {
			p, n := r, next
			alter(&p, &n)
			if got, _, err := turn.ScreenInput(p, n); err != ErrConflict || got.Text != "" {
				t.Fatal(got, err)
			}
		}
	}
}

func TestRestoredSubmittedAliasMustMatchEngine(t *testing.T) {
	for _, tc := range []struct {
		engine string
		legacy bool
		text   string
		valid  bool
	}{
		{"codex", false, "读 合成/表.txt", true},
		{"codex", true, "读 合成/表.txt", false},
		{"codex", false, "读 其他/表.txt", false},
		{"claude", false, "读 合成/表.txt", false},
		{"claude", false, "读 @合成/表.txt", true},
	} {
		x := newFixtureLoop()
		x.backend.SetLegacySubmittedText(tc.legacy)
		r, err := x.queue.Submit("ws01", "ext-review", "review", "读 @合成/表.txt")
		var turn Turn
		if err != nil || turn.SetChatEngine(tc.engine) != nil {
			t.Fatal(err)
		}
		saved := SavedScreen{Handle: "term_sample", Lines: []string{"90% context left"}, Text: tc.text}
		err = x.backend.RestoreAccepted(x.queue, &x.source, r.ID, &turn, saved, x.now)
		if !tc.valid {
			if err != ErrConflict || len(x.backend.bindings) != 0 || len(x.source.panes) != 0 {
				t.Fatal(tc, err)
			}
			continue
		}
		got, ok := turn.SavedScreen()
		if err != nil || !ok || got.Text != tc.text || turn.screenAgent() != tc.engine {
			t.Fatal(tc, err, got)
		}
	}
}
