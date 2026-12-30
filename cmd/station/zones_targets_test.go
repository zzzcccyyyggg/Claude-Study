package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wscompute/orca"
)

func configForTargets(t *testing.T, body string) (string, orcaLaunch) {
	t.Helper()
	name := filepath.Join(t.TempDir(), "合成 配置.json")
	if err := os.WriteFile(name, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, e := parseOrcaOptions([]string{"-target-config", name, "-target-home", "/home/demoacct"})
	if e != nil || cfg.targets == nil {
		t.Fatal(e)
	}
	return name, cfg
}

func TestOrcaTargetsStableRoster(t *testing.T) {
	name, cfg := configForTargets(t, `{"worktree":"branch:global","targets":{"claude":{"environment":"ws01","worktree":"name:private"},"codex":{"environment":"ws01"}}}`)
	// The operator's startup choice survives modifying and removing the source.
	if e := os.WriteFile(name, []byte(`{"worktree":"branch:changed"}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Remove(name); e != nil {
		t.Fatal(e)
	}
	z, e := newZonesLaunch(false, cfg)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(z.close)
	if e := z.bindOrcaTargets(t.Context(), new(orca.CLIProcess), *cfg.targets); e != nil {
		t.Fatal(e)
	}
	f := &collectionFlow{t, z}
	query := func(thread string) zoneInput { return zoneInput{Op: "assistant-status", Mode: "target", ID: thread} }
	match := func(thread, source, selector string) {
		t.Helper()
		got := f.send(query(thread), "assistant-status")
		if got["worktree"] != selector || got["source"] != source || got["thread"] != thread || got["workspace"] != "ws01" {
			t.Fatal(got)
		}
	}
	f.reject(query(""))
	f.reject(query("ext-claude-2"))
	f.reject(query("ext-codex-1"))
	match("ext-claude", "target", "name:private")
	match("ext-codex", "worktree", "branch:global")
	f.reject(query("ext-claude-g1"))
	match("ext-codex-g1", "worktree", "branch:global")
	f.send(zoneInput{Op: "roster", Roster: json.RawMessage(`{"contacts":[{"name":"乙"},{"name":"主控"}]}`)}, "roster")
	match("ext-claude-2", "worktree", "branch:global")
	match("ext-claude", "target", "name:private")
	f.reject(query("ext-codex-g1"))
	f.send(zoneInput{Op: "roster", Roster: json.RawMessage(`{"contacts":[{"name":"乙"}]}`)}, "roster")
	f.reject(query("ext-claude"))
	match("ext-claude-2", "worktree", "branch:global")
	f.panel("POST", "/ws02/orcalink", `{"on":false}`, 200)
	f.reject(query("ext-claude-2"))
}

func TestOrcaTargetsLaunchDefault(t *testing.T) {
	for _, tc := range []struct{ body, agent string }{
		{`{"targets":{"codex":{"environment":"ws01","worktree":"branch:demo"}}}`, "codex"},
		{`{"defaultTarget":"codex"}`, "claude"},
	} {
		_, cfg := configForTargets(t, tc.body)
		z, e := newZonesLaunch(false, cfg)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(z.close)
		f := &collectionFlow{t, z}
		first := f.send(assistMessage("first", "请确认"), "forward")
		if first["agent"] != tc.agent || first["thread"] != "ext-"+tc.agent {
			t.Fatal(first)
		}
	}
}

func TestOrcaTargetsFileGuard(t *testing.T) {
	p, _ := configForTargets(t, `{}`)
	for _, args := range [][]string{
		{"-target-config", "", "-worktree", "name:other"}, {"-target-config", p, "-worktree", "name:other"},
		{"-worktree", "name:other", "-target-config", p}, {"-target-config", p, "-target-config", p},
		{"-target-config", filepath.Dir(p)}, {"-target-config", filepath.Base(p)}, {"-target-config", p + ".missing"},
	} {
		if _, err := parseOrcaOptions(args); err == nil {
			t.Fatal("accepted conflicting or invalid config", args)
		}
	}
	if err := os.Symlink(p, p+".link"); err == nil {
		if _, err := readOrcaTargets(p+".link", ""); err == nil {
			t.Fatal("accepted linked file")
		}
	}
	for _, body := range []string{"", "{", strings.Repeat(" ", 64<<10) + "{}", `{"targets":{"claude":{"environment":"ws02"}}}`, `{"targets":{"claude":{"environment":"ws01","mode":"attach"}}}`} {
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readOrcaTargets(p, ""); err == nil {
			t.Fatal("accepted invalid target config")
		}
	}
}
