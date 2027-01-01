package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func checkHumanAudit(t *testing.T, dir string, actions []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "audit-human.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	if len(lines) != len(actions)+1 || lines[len(actions)] != "" {
		t.Fatalf("wrong line count or missing LF: %q", raw)
	}
	for i, action := range actions {
		var row map[string]string
		if err := json.Unmarshal([]byte(lines[i]), &row); err != nil {
			t.Fatal(err)
		}
		when, err := time.Parse(time.RFC3339, row["at"])
		want := `{"action":"` + action + `","at":"` + when.UTC().Format(time.RFC3339) + `"}`
		if err != nil || lines[i] != want {
			t.Fatalf("audit %d: got %q, want %q", i, lines[i], want)
		}
	}
}

func TestControlRepeatedActionsAndStopLatch(t *testing.T) {
	dir := withStateDir(t)
	steps := []struct {
		action          string
		paused, stopped bool
	}{
		{"resume", false, false}, {"pause", true, false}, {"pause", true, false},
		{"stop", true, true}, {"stop", true, true}, {"resume", false, true},
		{"resume", false, true}, {"pause", true, true},
	}
	var actions []string
	for _, step := range steps {
		if err := run([]string{step.action}); err != nil {
			t.Fatal(err)
		}
		actions = append(actions, step.action)
		got, err := os.ReadFile(filepath.Join(dir, "control.json"))
		want, _ := json.Marshal(controlState{Paused: step.paused, Stopped: step.stopped})
		if err != nil || !bytes.Equal(got, append(want, '\n')) {
			t.Fatalf("%v: %s (%v)", actions, got, err)
		}
	}
	checkHumanAudit(t, dir, actions)
}

func TestControlReadsOriginalJSONShape(t *testing.T) {
	dir := withStateDir(t)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "control.json")
	var actions []string
	for _, tc := range []struct{ input, action, want string }{
		{`{"future":{"name":"EXTRA"},"paused":true}`, "stop", `{"paused":true,"stopped":true}`},
		{`{"paused":null,"Stopped":true}`, "resume", `{"paused":false,"stopped":true}`},
		{`{"paused":false,"paused":true}`, "stop", `{"paused":true,"stopped":true}`},
		{`null`, "pause", `{"paused":true,"stopped":false}`},
	} {
		if err := os.WriteFile(name, []byte(tc.input), 0600); err != nil {
			t.Fatal(err)
		}
		if err := run([]string{tc.action}); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(name)
		if err != nil || string(got) != tc.want+"\n" {
			t.Fatalf("%s produced %q (%v)", tc.action, got, err)
		}
		actions = append(actions, tc.action)
	}
	checkHumanAudit(t, dir, actions)
}

func TestControlRejectsBadJSONBeforeWriting(t *testing.T) {
	dir := withStateDir(t)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "control.json")
	for _, text := range []string{"", `{}{}`, `{"paused":"INPUT_MARKER"}`, `{"stopped":1}`, `[]`} {
		if err := os.WriteFile(name, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if err := run([]string{"stop"}); err == nil || strings.Contains(err.Error(), "INPUT_MARKER") {
			t.Fatalf("bad input diagnostic: %v", err)
		}
		got, err := os.ReadFile(name)
		if err != nil || string(got) != text {
			t.Fatal("changed invalid input")
		}
		if _, err := os.Stat(filepath.Join(dir, "audit-human.jsonl")); !os.IsNotExist(err) {
			t.Fatal("audited a failed write")
		}
	}
}

func TestControlCommitPrecedesAudit(t *testing.T) {
	dir := withStateDir(t)
	audit := filepath.Join(dir, "audit-human.jsonl")
	if err := os.MkdirAll(audit, 0700); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"stop"}); err == nil {
		t.Fatal("audit failure hidden")
	}
	got, err := os.ReadFile(filepath.Join(dir, "control.json"))
	if err != nil || string(got) != `{"paused":false,"stopped":true}`+"\n" {
		t.Fatal("lost stop during audit failure", err)
	}
	if err := os.Remove(audit); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"stop"}); err != nil {
		t.Fatal(err)
	}
	checkHumanAudit(t, dir, []string{"stop"})
}
