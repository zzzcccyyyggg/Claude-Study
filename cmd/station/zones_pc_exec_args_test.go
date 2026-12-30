package main

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"wscompute/station"
)

// These tests inspect wire values only. No execution worker is created.
func TestPCExecArgsOptions(t *testing.T) {
	args := []string{"--超时", "009", "-e", "B=a=b", "--bg", "--在", "样例_001", "-e", "A=", "--", "-sample", "", "--bg", "--", "--超时", "2", "'参数'", "\n"}
	original := slices.Clone(args)
	got, ok := parsePCExec(args)
	if !ok || !got.Bg || got.TimeoutSec != 540 || got.Project != "样例_001" ||
		!slices.Equal(got.Env, []string{"B=a=b", "A="}) || !slices.Equal(got.Argv, original[10:]) {
		t.Fatal(got, ok)
	}
	if !slices.Equal(args, original) {
		t.Fatal("modified input")
	}
	args[10] = "changed"
	if got.Argv[0] != "-sample" {
		t.Fatal("aliased argv")
	}
	start, err := got.Start("parser-only")
	if err != nil || start.Dir != "/home/dev/项目/样例_001" || start.ID != "parser-only" ||
		!slices.Equal(start.Argv, got.Argv) || !slices.Equal(start.Env, got.Env) ||
		start.Bg != got.Bg || start.TimeoutSec != got.TimeoutSec {
		t.Fatal(start, err)
	}
	for _, tail := range [][]string{{"sample"}, {"sample", "--bg", "-e", "A="}, {"sample", "--在", "..", "--", ""}, {" ", "\t"}} {
		cmd, ok := parsePCExec(tail)
		if !ok || !reflect.DeepEqual(cmd, station.NativeCommand{Argv: tail}) {
			t.Fatal(cmd, ok)
		}
	}
}

func TestPCExecArgsInvalid(t *testing.T) {
	for i, args := range [][]string{
		{}, {""}, {"--"}, {"--", ""}, {"-"}, {"-invalid", "sample"}, {"--bg"}, {"--bg", "--bg", "sample"},
		{"--在", "样例", "--在", "样例", "sample"}, {"--超时", "1", "--超时", "2", "sample"},
		{"--超时", "0", "sample"}, {"--超时", "481", "sample"}, {"--超时", "0001", "sample"},
		{"--超时", "+1", "sample"}, {"--超时", "-1", "sample"}, {"--超时", "１", "sample"},
		{"--在"}, {"--超时"}, {"-e"}, {"--在", "", "sample"}, {"--在", "..", "sample"},
		{"--在", ".cOdEX", "sample"}, {"--在", ".Pc", "sample"}, {"--在", "目录/子目录", "sample"},
		{"--在", "々", "sample"}, {"--在", "⼀", "sample"}, {"--在", "〆", "sample"},
		{"-e", "bad", "sample"}, {"-e", "=x", "sample"}, {"-e", "A=1", "-e", "A=2", "sample"},
		{"-e", "1A=", "sample"}, {"-e", "名=值", "sample"}, {"-e", "A-B=v", "sample"},
		{"-e", "A=\x00", "sample"}, {"-e", "A=\xff", "sample"}, {"sample", "\x00"}, {"sample", "\xff"},
	} {
		if got, ok := parsePCExec(args); ok || !reflect.DeepEqual(got, station.NativeCommand{}) {
			t.Fatal("accepted or partial result", i)
		}
	}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "no_proxy", "all_proxy", "JAVA_TOOL_OPTIONS"} {
		if _, ok := parsePCExec([]string{"-e", key + "=", "sample"}); ok {
			t.Fatal("reserved key", key)
		}
	}
}

func TestPCExecArgsLimits(t *testing.T) {
	check := func(want bool, args ...string) {
		t.Helper()
		if _, ok := parsePCExec(args); ok != want {
			t.Fatalf("args count=%d, accepted=%t", len(args), ok)
		}
	}
	for _, project := range []string{"〇", "样例-1.0", "\uf900", "\U0002fa1d", "\U000323af", strings.Repeat("样", 85)} {
		check(true, "--在", project, "--超时", "480", "sample")
	}
	check(false, "--在", strings.Repeat("样", 85)+"A", "sample")
	m := strings.Repeat("a", 128)
	value := strings.Repeat("x", 32<<10)
	check(true, "-e", m+"="+value, "sample")
	check(false, "-e", m+"a=", "sample")
	check(false, "-e", m+"="+value+"x", "sample")
	var env []string
	for i := range 32 {
		env = append(env, "-e", fmt.Sprintf("E%d=", i))
	}
	check(true, append(env, "sample")...)
	check(false, append(env, "-e", "E32=", "sample")...)
	many := make([]string, 4096)
	many[0] = "sample"
	check(true, many...)
	check(false, append(many, "")...)
	long := strings.Repeat("a", 512<<10-3)
	check(true, long, "b")
	check(false, long, "bb")
}

func TestPCExecArgsFrame(t *testing.T) {
	// Test the total bound independently of Go's JSON encoder. NUL is
	// forbidden, but 0x01 expands to six bytes and can fill the frame.
	const overhead = len(`{"t":"exec","id":1,"body":{"argv":[""]}}`)
	for _, pair := range []struct {
		value string
		size  int
	}{
		{"", 0}, {"<>&", 3}, {"\u2028\u2029", 6}, {`\u2028\u2029`, 14}, {"\\\u2028", 5},
		{"\t\n\b\r\f\"\\", 14},
	} {
		remaining := 1<<20 - overhead - pair.size
		text := pair.value + strings.Repeat("\x01", remaining/6) + strings.Repeat("x", remaining%6)
		if _, ok := parsePCExec([]string{text}); !ok {
			t.Fatalf("exact frame rejected with %q", pair.value)
		}
		if _, ok := parsePCExec([]string{text + "x"}); ok {
			t.Fatalf("oversize frame accepted with %q", pair.value)
		}
	}
}
