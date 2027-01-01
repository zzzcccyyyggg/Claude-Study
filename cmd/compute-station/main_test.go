package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func withStateDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	old, had := os.LookupEnv(stateEnv)
	if err := os.Setenv(stateEnv, dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if had {
			_ = os.Setenv(stateEnv, old)
		} else {
			_ = os.Unsetenv(stateEnv)
		}
	})
	return dir
}

func TestRunVersion(t *testing.T) {
	if err := run([]string{"--version"}); err != nil {
		t.Fatal(err)
	}
}

func TestControlActionsPersistAndAudit(t *testing.T) {
	dir := withStateDir(t)
	for _, action := range []string{"pause", "resume", "stop"} {
		if err := run([]string{action}); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	var state controlState
	raw, err := os.ReadFile(filepath.Join(dir, "control.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	if state.Paused || !state.Stopped {
		t.Fatalf("state = %#v", state)
	}
	audit, err := os.Open(filepath.Join(dir, "audit-human.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer audit.Close()
	scanner := bufio.NewScanner(audit)
	var actions []string
	for scanner.Scan() {
		var entry struct {
			Action string `json:"action"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			t.Fatal(err)
		}
		actions = append(actions, entry.Action)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(actions, ",") != "pause,resume,stop" {
		t.Fatalf("audit actions = %v", actions)
	}
	if info, err := os.Stat(filepath.Join(dir, "control.json")); err != nil {
		t.Fatal(err)
	} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("control mode = %v", info.Mode().Perm())
	}
}

func TestMCPInitAndCheck(t *testing.T) {
	dir := withStateDir(t)
	if err := run([]string{"mcp-init"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "mcp-auth"))
	if err != nil || !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("mcp dir = %v, err = %v", info, err)
	}
	policy := `{"servers":{"docs":["search","open"]}}`
	if err := os.WriteFile(filepath.Join(dir, "mcp-policy.json"), []byte(policy), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"mcp-check", "docs", "search"}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"mcp-check", "docs", "delete"}); err == nil {
		t.Fatal("unauthorized tool accepted")
	}
	if err := run([]string{"mcp-check", "docs", "getToken"}); err == nil {
		t.Fatal("secret tool accepted")
	}
}

func TestPairAndRunRefuseWithoutSideEffects(t *testing.T) {
	dir := withStateDir(t)
	for _, action := range []string{"pair", "run"} {
		err := run([]string{action})
		if err == nil || !strings.Contains(err.Error(), "refuses SSH") {
			t.Fatalf("%s error = %v", action, err)
		}
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused command created state dir: %v", err)
	}
}

func TestStateDirectoryRejectsRelativePath(t *testing.T) {
	old, had := os.LookupEnv(stateEnv)
	t.Cleanup(func() {
		if had {
			_ = os.Setenv(stateEnv, old)
		} else {
			_ = os.Unsetenv(stateEnv)
		}
	})
	if err := os.Setenv(stateEnv, "relative"); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"pause"}); err == nil {
		t.Fatal("relative state path accepted")
	}
}

func TestStateDirectoryRejectsSymlinkAncestor(t *testing.T) {
	root := t.TempDir()
	actual := filepath.Join(root, "actual")
	if err := os.Mkdir(actual, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(actual, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	old, had := os.LookupEnv(stateEnv)
	t.Cleanup(func() {
		if had {
			_ = os.Setenv(stateEnv, old)
		} else {
			_ = os.Unsetenv(stateEnv)
		}
	})
	if err := os.Setenv(stateEnv, filepath.Join(link, "state")); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"pause"}); err == nil {
		t.Fatal("symlink ancestor accepted")
	}
}
