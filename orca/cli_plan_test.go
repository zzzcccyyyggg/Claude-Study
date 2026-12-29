package orca_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"wscompute/orca"
	"wscompute/wxbridge"
)

func TestCLIPlanPhases(t *testing.T) {
	r := orca.Receipt{Workspace: "ws01", Agent: "codex", Sender: "ext-codex-g1", Text: "读 @data/file.txt\n见 @示例  "}
	const h = "term_Ab-12"
	const cmd = "codex -m demo-v1 -c model_reasoning_effort=ultra"
	read := []string{"read", "--terminal", h, "--screen"}
	wait := func(ms string) []string {
		return []string{"wait", "--terminal", h, "--for", "tui-idle", "--timeout-ms", ms}
	}
	send := []string{"send", "--terminal", h, "--text", "读 data/file.txt\n见 @示例 ", "--enter", "--wait-submit", "10"}
	tests := []struct {
		phase, handle, retry string
		args                 []string
		ms                   int
	}{
		{"open", "", "", nil, 0},
		{"open", "", "re-try", nil, 0},
		{"list", "", "", []string{"list"}, 30_000},
		{"create", "", "", []string{"create", "--worktree", "path:/home/ws01", "--title", r.Sender, "--command", cmd}, 60_000},
		{"relist", "", "", []string{"list"}, 30_000},
		{"before", h, "", read, 30_000},
		{"idle", h, "", wait("3000"), 33_000},
		{"send", h, "", send, 50_000},
		{"send", h, "re-try", append(slices.Clone(send), "--retry-request", "re-try"), 50_000},
		{"wait", h, "", wait("60000"), 90_000},
		{"probe", h, "", read, 30_000},
		{"after", h, "", read, 30_000},
		{"probe-idle", h, "", wait("1"), 30_001},
		{"close", h, "", []string{"close", "--terminal", h}, 30_000},
	}
	for _, tc := range tests {
		p, err := orca.CLIPlanFor(r, orca.Transition{Next: tc.phase, Handle: tc.handle, Retry: tc.retry}, cmd)
		want := []string{}
		if tc.ms > 0 {
			want = append([]string{"orca", "terminal"}, tc.args...)
			want = append(want, "--environment", r.Workspace, "--json")
		}
		if err != nil || p.Args == nil || p.TimeoutMS != tc.ms || !slices.Equal(p.Args, want) {
			t.Fatalf("%s: %+v %v", tc.phase, p, err)
		}
		if tc.phase == "open" {
			raw, err := json.Marshal(p)
			if err != nil || string(raw) != `{"args":[],"timeout_ms":0}` {
				t.Fatalf("open JSON %s %v", raw, err)
			}
		}
	}
}

func TestCLIPlanModelChoices(t *testing.T) {
	for _, agent := range []string{"claude", "codex"} {
		for _, suffix := range []string{"", "-2", "-g1", "-g37", "-18446744073709551615"} {
			r := orca.Receipt{Workspace: "ws08", Agent: agent, Sender: "ext-" + agent + suffix}
			for _, m := range []string{"", "Demo.2_0-a", strings.Repeat("a", 64), "unsupported name"} {
				for _, strength := range []string{"", "minimal", "low", "medium", "HIGH", "xhigh", "max", "ultra"} {
					command := wxbridge.ModelChoice{Agent: agent, Model: m, Effort: strength}.Command()
					got, e := orca.CLIPlanFor(r, orca.Transition{Next: "create"}, command)
					if e != nil || got.Args[4] != "path:/home/ws08" || got.Args[6] != r.Sender || got.Args[8] != command {
						t.Fatalf("%s: %+v %v", command, got, e)
					}
				}
			}
		}
	}
}

func TestCLIPlanInertText(t *testing.T) {
	for _, pair := range [][2]string{
		{"@dir/demo @path/foo@bar @name", "dir/demo path/foo@bar @name "},
		{"\t  @dir/中文.txt \n @sample@name/file\t  ", "\t  dir/中文.txt \n @sample@name/file "},
		{"@a@x/f ordinary@name @", "@a@x/f ordinary@name @ "},
		{"--json \"quoted\"\r\n two words", "--json \"quoted\"\r\n two words"},
		{"@parent/dir/file  ", "parent/dir/file  "},
	} {
		for i, agent := range []string{"claude", "codex"} {
			r := orca.Receipt{Workspace: "ws02", Agent: agent, Sender: "ext-" + agent, Text: pair[0]}
			n := orca.Transition{Next: "send", Handle: "term_1", Retry: strings.Repeat("字", 200)}
			p, err := orca.CLIPlanFor(r, n, "")
			if err != nil || len(p.Args) != 15 || p.Args[6] != pair[i] || p.Args[11] != n.Retry {
				t.Fatalf("send %v %v", p, err)
			}
			r.Text = p.Args[6]
			p.Args[6] = "changed"
			again, err := orca.CLIPlanFor(r, n, "")
			if err != nil || again.Args[6] != pair[i] {
				t.Fatalf("resend changed text: %v %v", again, err)
			}
		}
	}
}

func TestCLIPlanRejectsInvalidInput(t *testing.T) {
	r := orca.Receipt{Workspace: "ws01", Agent: "claude", Sender: "ext-claude", Text: "test"}
	create := orca.Transition{Next: "create"}
	send := orca.Transition{Next: "send", Handle: "term_a"}
	reject := func(r orca.Receipt, n orca.Transition, c string, want error) {
		t.Helper()
		got, e := orca.CLIPlanFor(r, n, c)
		if e != want || got.Args != nil || got.TimeoutMS != 0 {
			t.Fatalf("invalid input produced plan %+v or error %v, want %v", got, e, want)
		}
	}
	for _, ws := range []string{"", "ws00", "ws09", "ws010", "WS01", "ws01\n", "../ws01", "ws01/x", "ws1", "ws０１"} {
		x := r
		x.Workspace = ws
		reject(x, create, "", orca.ErrInvalid)
	}
	for _, s := range []string{"", "someone", "ext-codex", "ext-claude-0", "ext-claude-1", "ext-claude-02", "ext-claude-g", "ext-claude-g0", "ext-claude-18446744073709551616", "ext-claude-+2", "ext-claude\n"} {
		x := r
		x.Sender = s
		reject(x, create, "", orca.ErrInvalid)
	}
	x := r
	x.Agent = "other"
	x.Sender = "ext-other"
	reject(x, create, "", orca.ErrInvalid)
	for _, s := range []string{"codex", "Claude", "claude ", " claude", "claude\n", "claude  --model a", "claude --model A", "claude --model ../x", "claude --model _a", "claude --model " + strings.Repeat("a", 65), "claude --model x --model y", "claude --effort xhigh --model y", "claude --effort minimal", "claude --effort ultra", "claude -m model", "claude --model x; echo", "claude --model x\x00", "claude --unknown"} {
		reject(r, create, s, orca.ErrInvalid)
		reject(r, send, s, orca.ErrInvalid)
	}
	x = r
	x.Agent = "codex"
	x.Sender = "ext-codex"
	for _, s := range []string{"codex --model alpha", "codex -c other=low", "codex -m m -c model_reasoning_effort=other", "codex -m m -c model_reasoning_effort=high -c model_reasoning_effort=low"} {
		reject(x, create, s, orca.ErrInvalid)
	}
	for _, s := range []string{"", "  ", "\n", "a\x00", "a\x1b", "a\x7f", "\xff", strings.Repeat("a", (1<<20)+1)} {
		x := r
		x.Text = s
		reject(x, send, "", orca.ErrInvalid)
	}
	for _, s := range []string{" ", "a\n", "a\x00", "a\x1b", "\xff", strings.Repeat("字", 201)} {
		n := send
		n.Retry = s
		reject(r, n, "", orca.ErrInvalid)
	}
	for _, n := range []orca.Transition{
		{}, {Next: "keys", Handle: "term_a"}, {Next: "interrupt", Handle: "term_a"}, {Next: "send"},
		{Next: "list", Handle: "term_a"}, {Next: "open", Handle: "term_a"}, {Next: "wait", Handle: "term_a", Retry: "sample"},
		{Next: "create", Retry: "sample"}, {Next: "before", Handle: "term_../x"}, {Next: "send", Handle: "term_"},
		{Next: "close", Handle: "term_" + strings.Repeat("b", 81)}, {Next: "create", Delay: -1},
	} {
		reject(r, n, "", orca.ErrInvalid)
	}
	reject(r, orca.Transition{Next: "list", Delay: 1}, "", orca.ErrNotReady)
}
