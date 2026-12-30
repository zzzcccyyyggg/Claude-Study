package orca

import (
	"strings"
	"testing"
)

func TestTargetConfigDiscovery(t *testing.T) {
	for _, tc := range []struct{ raw, home, agent, path, source string }{
		{"", "", "claude", "path:/home/ws08", "workspace"},
		{"null", "/home/ws08\n", "claude", "path:/home/ws08", "workspace"},
		{`{"worktree":null,"targets":null,"defaultTarget":"codex"}`, "/home/build-1\n", "codex", "path:/home/build-1", "target-home"},
		{`{"defaultTarget":"other","contact":"untrusted","quote":"inline"}`, "/home/用户名", "claude", "path:/home/ws08", "workspace"},
		{`{"defaultTarget":["codex"],"worktree":"name:演示 一"}`, "/home/demo", "claude", "name:演示 一", "worktree"},
		{`{"worktree":"path:/home/ws08"}`, "", "claude", "path:/home/ws08", "worktree"},
	} {
		c, e := ParseTargetConfig([]byte(tc.raw), []string{"ws08", "ws00", "WS01", "ws08", "ws1"}, tc.home)
		if e != nil || c.Default() != tc.agent || c.Workspace() != "ws08" || c.Fallback() != tc.path {
			t.Fatalf("%s: %+v %v", tc.raw, c, e)
		}
		for _, agent := range []string{"claude", "codex"} {
			if !c.HasPrimaryTarget(agent) {
				t.Fatalf("default configuration omitted %s", agent)
			}
			for _, suffix := range []string{"", "-2", "-g1", "-g18446744073709551615"} {
				thread := "ext-" + agent + suffix
				v, err := c.Select(agent, thread)
				if err != nil || v != tc.path || c.Source(agent, thread) != tc.source {
					t.Fatalf("%s %s: %q %v", tc.raw, thread, v, err)
				}
			}
		}
	}
}

func TestTargetConfigPerAgentAndRosterSlot(t *testing.T) {
	raw := []byte(`{
	  "worktree":"name:通用", "defaultTarget":"codex",
	  "targets":{
	    "codex":{"agent":"codex","environment":"ws03","mode":"own","terminal":"codex",
	             "title":"ext-codex","command":"codex","worktree":"branch:demo/一"},
	    "claude":{"agent":"claude","environment":"ws03"}
	  }
	}`)
	env := []string{"ws02", "ws03", "ws03"}
	c, err := ParseTargetConfig(raw, env, "/home/synth")
	if err != nil || c.Workspace() != "ws03" || c.Default() != "codex" || c.Fallback() != "name:通用" {
		t.Fatalf("%+v %v", c, err)
	}
	// The caller's configuration and environment slice cannot mutate the binding.
	clear(raw)
	clear(env)
	for _, tc := range []struct{ agent, thread, want, source string }{
		{"codex", "ext-codex", "branch:demo/一", "target"},
		{"claude", "ext-claude", "name:通用", "worktree"},
		{"codex", "ext-codex-2", "name:通用", "worktree"},
		{"codex", "ext-codex-g1", "name:通用", "worktree"},
	} {
		v, err := c.Select(tc.agent, tc.thread)
		if err != nil || v != tc.want || c.Source(tc.agent, tc.thread) != tc.source {
			t.Errorf("%s: %q %v", tc.thread, v, err)
		}
	}
}

func TestTargetConfigAbsentTargetAndMissingTree(t *testing.T) {
	c, err := ParseTargetConfig([]byte(`{"defaultTarget":"claude","targets":{"codex":{"environment":"ws01"}}}`),
		[]string{"ws01"}, "/home/synth")
	if err != nil || c.Default() != "codex" || c.Fallback() != "path:/home/synth" ||
		!c.HasPrimaryTarget("codex") || c.HasPrimaryTarget("claude") || c.HasPrimaryTarget("other") {
		t.Fatalf("%+v %v", c, err)
	}
	for _, tc := range []struct{ agent, thread, reason string }{
		{"claude", "ext-claude", "no-target"},
		{"codex", "ext-codex", "no-worktree"},
		{"codex", "ext-claude", "no-target"},
		{"codex", "ext-codex-1", "no-target"},
		{"codex", "ext-codex-g0", "no-target"},
		{"codex", "ext-codex-18446744073709551616", "no-target"},
		{"other", "ext-other-2", "no-target"},
	} {
		v, e := c.Select(tc.agent, tc.thread)
		if e == nil || e.Error() != tc.reason || v != "" || c.Source(tc.agent, tc.thread) != "" {
			t.Errorf("%s: %q %v", tc.thread, v, e)
		}
	}
	for _, thread := range []string{"ext-claude-2", "ext-claude-g1"} {
		v, e := c.Select("claude", thread)
		if e != nil || v != c.Fallback() || c.Source("claude", thread) != "target-home" {
			t.Errorf("%s: %q %v", thread, v, e)
		}
	}
	if _, e := (TargetConfig{}).Select("claude", "ext-claude"); e == nil {
		t.Fatal("accepted zero config")
	}
}

func TestTargetConfigRejectsInvalidOrUnbound(t *testing.T) {
	for _, tc := range []struct{ raw, reason string }{
		{`[1]`, "bad-config"}, {`{} {}`, "bad-config"}, {"\xff", "bad-config"},
		{`{"worktree":"path:/a","work\u0074ree":"name:other"}`, "bad-config"},
		{`{"command":"codex"}`, "bad-config"}, {`{"Worktree":"name:x"}`, "bad-config"},
		{`{"worktree":false}`, "bad-worktree"}, {`{"worktree":1}`, "bad-worktree"},
		{`{"worktree":["name:test"]}`, "bad-worktree"}, {`{"worktree":"","targets":{}}`, "bad-worktree"},
		{`{"targets":{}}`, "bad-targets"}, {`{"targets":"not an object"}`, "bad-targets"},
		{`{"targets":{"claude":"ws01"}}`, "bad-targets"},
		{`{"targets":{"other":{"environment":"ws01"}}}`, "bad-targets"},
		{`{"targets":{"codex":{"environment":"ws01"},"codex":{"environment":"ws01"}}}`, "bad-targets"},
		{`{"targets":{"codex":{"environment":"ws01"},"claude":{"environment":"ws02"}}}`, "bad-targets"},
		{`{"targets":{"codex":{"environment":"ws03"}}}`, "bad-targets"},
		{`{"targets":{"codex":{"environment":"ws09"}}}`, "bad-targets"},
		{`{"targets":{"codex":{"worktree":"name:demo"}}}`, "bad-targets"},
	} {
		v, err := ParseTargetConfig([]byte(tc.raw), []string{"ws01", "ws02"}, "")
		if err == nil || err.Error() != tc.reason || v != (TargetConfig{}) {
			t.Errorf("%q: %v %+v", tc.raw, err, v)
		}
	}
	for _, field := range []string{
		`"mode":"attach"`, `"agent":"claude"`, `"terminal":"other"`, `"title":"ext-codex-g1"`,
		`"title":false`, `"command":"codex -m demo"`, `"command":""`, `"command":"claude"`,
		`"worktree":null`, `"worktree":"branch:"`, `"environment":"ws01"`, `"extra":1`,
	} {
		raw := `{"targets":{"codex":{"environment":"ws01",` + field + `}}}`
		if _, err := ParseTargetConfig([]byte(raw), []string{"ws01"}, ""); err == nil || err.Error() != "bad-targets" {
			t.Errorf("%s: %v", field, err)
		}
	}
	for _, tc := range []struct{ env, reason string }{
		{"ws01 ws02 ws01", "many-orca"}, {"ws0 WS01 ws9", "no-orca"}, {"", "no-orca"},
	} {
		if _, err := ParseTargetConfig(nil, strings.Fields(tc.env), ""); err == nil || err.Error() != tc.reason {
			t.Errorf("%s: %v", tc.env, err)
		}
	}
}
