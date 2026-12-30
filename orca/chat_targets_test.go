package orca

import (
	"slices"
	"testing"
)

func TestChatTargetOrderedSelection(t *testing.T) {
	env := []string{"ws01"}
	cfg := []byte(`{"worktree":"name:common","targets":{"Writer":{"environment":"ws01"},"Analyst":{"environment":"ws01","worktree":"branch:review","agent":"codex"}}}`)
	c, err := ParseChatTargets(cfg, env, "")
	if err != nil || c.Default() != "Writer" || !slices.Equal(c.PrimaryNames(), []string{"Writer", "Analyst"}) {
		t.Fatal(err, c)
	}
	for _, tc := range []struct{ name, thread, want string }{
		{"Writer", "ext-Writer", "name:common"},
		{"Analyst", "ext-Analyst", "branch:review"},
		{"claude", "ext-claude-2", "name:common"},
		{"codex", "ext-codex-g1", "name:common"},
	} {
		if v, e := c.Select(tc.name, tc.thread); e != nil || v != tc.want {
			t.Fatal(tc, e, v)
		}
	}
	for _, bad := range []string{"ext-Analyst-2", "ext-analyst", "ext-Writer", "ext-Analyst-g1"} {
		if _, e := c.Select("Analyst", bad); e == nil {
			t.Fatal(bad)
		}
	}
	names := c.PrimaryNames()
	names[0] = "other"
	if c.PrimaryNames()[0] != "Writer" {
		t.Fatal("mutable table")
	}
	if _, e := ParseTargetConfig(cfg, env, ""); e == nil {
		t.Fatal("extended targets leaked to external CLI")
	}
}

func TestChatTargetInvalidAliases(t *testing.T) {
	for _, name := range []string{"", "Name/one", "-a", "1a", "A_B", "a.b", "claude-g1", "codex-2", "CON", "COM1", "lpt9", "CODEX", "abcdefghijklmnopqrstuvwxy12345678"} {
		if ValidChatName(name) {
			t.Fatal(name)
		}
	}
	for _, specs := range []string{
		`"Writer":{"environment":"ws01"},"writer":{"environment":"ws01"}`,
		`"Writer":{"environment":"ws01"},"Writer":{"environment":"ws01"}`,
		`"Writer":{"environment":"ws01","agent":"custom"}`,
		`"Writer":{"environment":"ws01","terminal":"other"}`,
		`"Writer":{"environment":"ws01","command":"other"}`,
		`"Writer":{"environment":"ws01","title":"ext-other"}`,
		`"WeChatBot":{"environment":"ws01","title":"ext-WeChatBot"}`,
		`"Writer":{"environment":"ws01","mode":"attach","terminal":"\n"}`,
		`"Writer":{"environment":"ws01","mode":"other"}`,
		`"Writer":{"environment":"ws01","worktree":"invalid"}`,
		`"Writer":{"environment":"ws01"},"Reader":{"environment":"ws02"}`,
	} {
		if _, err := ParseChatTargets([]byte(`{"targets":{`+specs+`}}`), []string{"ws01", "ws02"}, ""); err == nil {
			t.Fatal(specs)
		}
	}
}

func TestChatTargetExplicitDefault(t *testing.T) {
	cfg, err := ParseChatTargets([]byte(`{"targets":{"codex":{"environment":"ws01","worktree":"name:review"}}}`), []string{"ws01"}, "")
	spec, ok := cfg.Chat("codex")
	if err != nil || !ok || spec.Engine != "claude" {
		t.Fatal(err, spec)
	}
	automatic, err := ParseChatTargets(nil, []string{"ws01"}, "")
	spec, ok = automatic.Chat("codex")
	if err != nil || !ok || spec.Engine != "codex" {
		t.Fatal(err, spec)
	}
}

func TestChatTargetAttachSelection(t *testing.T) {
	c, e := ParseChatTargets([]byte(`{"worktree":"branch:shared","targets":{"Chat":{"environment":"ws01","mode":"attach","terminal":"Chat window"},"Review":{"environment":"ws01","mode":"attach","worktree":"name:manual"}}}`), []string{"ws01"}, "")
	spec, ok := c.Chat("Chat")
	if e != nil || !ok || spec.Mode != "attach" || spec.Terminal != "Chat window" || spec.Engine != "claude" {
		t.Fatal(e, spec)
	}
	if _, e = c.Select("Chat", "ext-Chat"); e != errNoTargetSelector {
		t.Fatal("attached pane inherited worktree", e)
	}
	if sel, e := c.Select("Review", "ext-Review"); e != nil || sel != "name:manual" {
		t.Fatal(sel, e)
	}
}

func TestChatTargetEnginePlan(t *testing.T) {
	item := Receipt{Workspace: "ws01", Agent: "Analyst", Sender: "ext-Analyst", Text: "@data/transfer/in/a.txt"}
	send := Transition{Next: "send", Handle: "term_example"}
	if _, e := CLIPlanForWorktree(item, send, "codex", ""); e == nil {
		t.Fatal("alias leaked into real CLI")
	}
	q, e := PlanForChat(item, send, "codex", "", "codex")
	if e != nil || !slices.Contains(q.Args, "data/transfer/in/a.txt") {
		t.Fatal(q, e)
	}
	item.Sender = "ext-Writer"
	if _, e := PlanForChat(item, send, "codex", "", "codex"); e == nil {
		t.Fatal("wrong sender")
	}
}
