package station

import (
	"slices"
	"strings"
	"testing"
)

func TestLocalCheckAdmission(t *testing.T) {
	project := "回合-ABC_123"
	for _, c := range []NativeCommand{
		{Project: project, Argv: []string{"sha256sum", "数据 甲.txt"}},
		{Project: project, Argv: []string{"wc", "-c", "样本.bin"}, Bg: true},
		{Project: project, Argv: []string{"pwd"}},
		{Argv: []string{"pwd"}}, {Argv: []string{"true"}}, {Argv: []string{"false"}},
		{Argv: []string{"sleep", "0"}}, {Argv: []string{"sleep", "30"}, TimeoutSec: 28800},
		{Argv: []string{"env"}}, {Argv: []string{"printenv"}}, {Argv: []string{"printenv", "LANG", "HTTP_PROXY"}},
		{Argv: []string{"echo"}}, {Argv: []string{"echo", "甲", "乙"}},
		{Argv: []string{"echo", strings.Repeat("A", 4096)}},
		{Argv: append([]string{"echo"}, slices.Repeat([]string{"a"}, 64)...)},
	} {
		if !ValidLocalCheck(c) {
			t.Fatalf("rejected %s", c.Argv[0])
		}
		c.Env = []string{"LANG=en_US.UTF-8"}
		if ValidLocalCheck(c) {
			t.Fatal("accepted caller environment")
		}
	}
	for _, argv := range [][]string{
		{"env", "true"}, {"env", "MODE=demo"}, {"printenv", "-0"}, {"printenv", "bad-key"}, {"printenv", "1"},
		nil, {}, {"unknown"}, {"true", "extra"}, {"false", "extra"}, {"pwd", "extra"},
		{"sha256sum", "sample.txt"}, {"wc", "-c", "sample.txt"},
		{"sleep"}, {"sleep", "+1"}, {"sleep", "-0"}, {"sleep", "31"}, {"sleep", "１"}, {"sleep", "0.1"},
		{"echo", "x\nx"}, {"echo", "a\x00b"}, {"echo", strings.Repeat("字", 1366)},
		append([]string{"echo"}, slices.Repeat([]string{"a"}, 65)...),
	} {
		if ValidLocalCheck(NativeCommand{Argv: argv}) {
			t.Fatal("invalid check accepted")
		}
	}
	for _, argv := range [][]string{
		{"env"}, {"printenv", "PATH"}, {"unknown"}, {"true"}, {"false"}, {"echo", "text"}, {"sleep", "0"}, {"pwd", "file"},
		{"sha256sum"}, {"sha256sum", "a", "b"}, {"wc", "file"}, {"wc", "-l", "file"}, {"wc", "-c", "a", "b"},
	} {
		if ValidLocalCheck(NativeCommand{Project: project, Argv: argv}) {
			t.Fatal("invalid project operation", argv)
		}
	}
	for _, timeout := range []int{-1, 28801} {
		if ValidLocalCheck(NativeCommand{Argv: []string{"pwd"}, TimeoutSec: timeout}) {
			t.Fatal(timeout)
		}
	}
}

func TestLocalCheckProjectBoundary(t *testing.T) {
	for _, name := range []string{"", ".", "..", "./file", "a/child", "dir\\child", "/root", "../parent", "nested/../file", "file/", "C:sample",
		"NUL.txt", "trailing ", "line\nbreak", ".ssh", ".pc", ".wscompute-replay", ".result-item.tmp", "文件.传输中", strings.Repeat("a", 256)} {
		if name != "" && ValidLocalCheck(NativeCommand{Project: name, Argv: []string{"pwd"}}) {
			t.Fatalf("project %q", name)
		}
		for _, argv := range [][]string{{"wc", "-c", name}, {"sha256sum", name}} {
			if ValidLocalCheck(NativeCommand{Project: "project", Argv: argv}) {
				t.Fatalf("file %q", name)
			}
		}
	}
}
