package main

import (
	"strings"
	"testing"
	"wscompute/station"
)

func TestParseScriptArgsSingleAndBatch(t *testing.T) {
	one, bg, err := parseScriptArgs([]string{"--bg", "项目/甲/hello.py", "参数"})
	if err != nil || !bg || len(one.Programs) != 1 || one.Programs[0].Program != "项目/甲/hello.py" || one.Programs[0].Args[0] != "参数" {
		t.Fatalf("single=%+v bg=%v err=%v", one, bg, err)
	}
	batch, bg, err := parseScriptArgs([]string{"--并行", "2", "项目/甲/a.py", ":::", "项目/乙/b.js", "x"})
	if err != nil || bg || batch.Parallel != 2 || len(batch.Programs) != 2 || batch.Programs[1].Args[0] != "x" {
		t.Fatalf("batch=%+v bg=%v err=%v", batch, bg, err)
	}
	implicit, _, err := parseScriptArgs([]string{"项目/甲/a.py", "项目/乙/b.js", "--并行", "2"})
	if err != nil || implicit.Parallel != 2 || len(implicit.Programs) != 2 {
		t.Fatalf("implicit=%+v err=%v", implicit, err)
	}
}

func TestParseScriptArgsRejectsUnsafeInputs(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"--bg"},
		{"--并行", "1", "项目/甲/a.py"},
		{"项目/a/a.txt"},
		{"项目/a/a.py", "\n"},
		{"项目/a/a.py", strings.Repeat("x", 4097)},
		{"--并行", "2", "项目/甲/a.py", ":::", "项目/甲/b.js"},
	} {
		if _, _, err := parseScriptArgs(args); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
}

func TestScriptJobValid(t *testing.T) {
	good := station.JobInfo{ID: "abc123", Task: "受控程序", State: "running"}
	if err := scriptJobValid(good); err != nil {
		t.Fatal(err)
	}
	bad := good
	bad.Task = "自检"
	if scriptJobValid(bad) == nil {
		t.Fatal("wrong task accepted")
	}
	done := station.JobInfo{ID: "abc123", Task: "受控程序", State: "done", TaskResult: station.TaskResult{Script: &station.ScriptResult{Stdout: "ok\n"}}}
	if err := scriptJobValid(done); err != nil {
		t.Fatal(err)
	}
}

func TestSafeScriptTextReplacesTerminalControls(t *testing.T) {
	got := safeScriptText("a\t\n\x1b\u202e秘密")
	if got != "a????秘密" {
		t.Fatalf("safe text = %q", got)
	}
}
