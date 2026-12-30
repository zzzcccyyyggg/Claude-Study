package orca

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

const replyProcessBlock = "Generated Image: └ synthetic Saved to: file:///fixture/image.png"

func TestReplyProcessBoundaries(t *testing.T) {
	const empty = "（生成了图片，没有别的文字）"
	for _, c := range []struct{ in, want string }{
		{replyProcessBlock, empty},
		{"x   " + replyProcessBlock + " !", "x!"},
		{"x-" + replyProcessBlock + "!", "x-!"},
		{"x" + replyProcessBlock, "x" + replyProcessBlock},
		{"前 " + replyProcessBlock + "后文", "前 " + replyProcessBlock + "后文"},
		{replyProcessBlock + "_1", replyProcessBlock + "_1"},
		{replyProcessBlock + " 一张.gif!", "!"},
		{"Generated Images:\u3000└ demo Saved to: file:///folder-\n file.GİF", empty},
		{"正文\n  Saved to: file:///note.py  \n\n\n  \n后文", "正文\n\n后文"},
		{"文字 Saved to: file:///tools/test.sh", "文字 Saved to: file:///tools/test.sh"},
		{"Generated Image: └ incomplete\n\ntext Saved to: file:///f.png", "Generated Image: └ incomplete\n\ntext Saved to: file:///f.png"},
		{strings.ToLower(replyProcessBlock), strings.ToLower(replyProcessBlock)},
	} {
		if got := StripProcess(c.in); got != c.want {
			t.Errorf("strip %q got %q want %q", c.in, got, c.want)
		}
	}
}

func TestReplyVersionedScreenCompletion(t *testing.T) {
	for _, mode := range []string{"current", "collect", "v11", "collect-v11", "v5"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t)
			h.prepare()
			h.ok("send", agentSent, "wait")
			step := h.b.Step
			want := "x!"
			switch mode {
			case "collect":
				step = h.b.StepCollect
			case "v11":
				step, want = h.b.StepV11, "x !"
			case "collect-v11":
				step, want = h.b.StepCollectV11, "x !"
			case "v5":
				step, want = h.b.StepV5, "x !"
			}
			raw := "x   " + replyProcessBlock + " !"
			frames := []Frame{
				{Kind: "wait", Handle: "term_a", Envelope: json.RawMessage(`{"ok":true,"result":` + agentIdle + `}`)},
				{Kind: "after", Handle: "term_a", Envelope: json.RawMessage(`{"ok":true,"result":{"terminal":{"tail":["› 进度","• ` + raw + `"]}}}`)},
			}
			for _, f := range frames {
				if _, err := step(h.q, h.now, h.id, &h.turn, f); err != nil {
					t.Fatal(f.Kind, err)
				}
			}
			if got, ok := h.q.PendingReply(h.id); !ok || got.Text != want {
				t.Fatalf("got %q want %q", got.Text, want)
			}
			if original, withheld := h.turn.ConsumeArchiveSource(); original != raw || withheld {
				t.Fatalf("lost original %q", original)
			}
		})
	}
}

func TestReplyDirectCompletion(t *testing.T) {
	const held = "（答复可能包含敏感信息，已暂缓投递）"
	for _, c := range []struct {
		raw, displayed, original string
		blocked                  bool
	}{
		{"正文", "正文", "", false},
		{replyProcessBlock, "（生成了图片，没有别的文字）", replyProcessBlock, false},
		{"Generated Image: └ 密码为四个汉字 Saved to: file:///demo.png", held, "", true},
		{"密码 " + replyProcessBlock + "：四个汉字", held, "", true},
	} {
		q := New()
		r := submit(t, q, "msg", "ext-codex")
		var turn Turn
		if err := turn.CompleteReply(q, r.ID, c.raw); err != nil {
			t.Fatal(err)
		}
		if got, ok := q.PendingReply(r.ID); !ok || got.Text != c.displayed {
			t.Fatal("unexpected direct reply")
		}
		if turn.CompleteReply(q, r.ID, "duplicate") == nil {
			t.Fatal("accepted second completion")
		}
		if raw, held := turn.ConsumeArchiveSource(); raw != c.original || held != c.blocked {
			t.Fatal("unexpected archive content")
		}
		if raw, held := turn.ConsumeArchiveSource(); raw != "" || held {
			t.Fatal("archive source can only be consumed once")
		}
	}
	q := New()
	r := submit(t, q, "msg", "ext-codex")
	turn := Turn{receipt: Receipt{ID: "another"}}
	if turn.CompleteReply(q, r.ID, replyProcessBlock) == nil || !q.Ready(r.ID) {
		t.Fatal("wrong receipt")
	}
	turn = Turn{}
	if turn.CompleteReply(q, r.ID, "\x00"+replyProcessBlock) == nil || !q.Ready(r.ID) {
		t.Fatal("invalid unfiltered content")
	}
}

func TestReplySplitVersions(t *testing.T) {
	s := "\x1c文字\x1f"
	a, _ := Split(s, "codex", "")
	b, _ := SplitV11(s, "codex", "")
	if !slices.Equal(a, []string{"[codex] 文字"}) || !slices.Equal(b, []string{"[codex] " + s}) {
		t.Fatal(a, b)
	}
	long := strings.Repeat("界", 5000)
	got, over := Split(long, "codex", "小王")
	if !over || len(got) != 3 || got[2] != "小王（3/3）：答复全文 5000 字，太长，上面是开头部分；全文存在通讯区里" {
		t.Fatal("unexpected group overflow")
	}
	old, _ := SplitV11(long, "codex", "小王")
	if old[2] != "小王（3/3）：原回复共 5000 字，当前仅展示开头。" {
		t.Fatal(old[2])
	}
	for _, split := range []func(string, string, string, string) ([]string, bool){SplitArchived, SplitArchivedV11} {
		parts, over := split(long, "codex", "小王", "answer.txt")
		if !over || parts[2] != got[2]+"（outbox/answer.txt）" {
			t.Fatal(parts[2])
		}
	}
	for _, bad := range []string{"", ".", "..", "C:drive", "../escape", `a\b`, "bad\nline"} {
		if parts, over := SplitArchived(long, "codex", "小王", bad); !over || !slices.Equal(parts, old) {
			t.Fatal("unsafe archive name", bad)
		}
	}
	for _, limits := range [][2]int{{0, 3}, {99, 0}, {-1, 2}, {2, 2}} {
		if parts, over := SplitWithLimits(long, "codex", "", limits[0], limits[1]); !over || parts != nil {
			t.Fatal("bad budget")
		}
	}
}

func TestReplyCustomPacer(t *testing.T) {
	if _, err := NewPacer(-1, 1); err == nil {
		t.Fatal("negative gap")
	}
	if _, err := NewPacer(0, 0); err == nil {
		t.Fatal("empty queue")
	}
	p, err := NewPacer(0, 2)
	if err != nil {
		t.Fatal(err)
	}
	zero := time.Unix(0, 0)
	p.Sent(zero)
	if !p.Reserve(zero) || p.Reserve(zero) || p.Wait(zero.Add(time.Minute-time.Nanosecond)) != time.Nanosecond || !p.Reserve(zero.Add(time.Minute)) {
		t.Fatal("wrong custom rate window")
	}
}
