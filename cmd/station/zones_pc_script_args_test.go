package main

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"wscompute/station"
)

func TestPCScriptArguments(t *testing.T) {
	const a, b, c = "项目/甲/a.PY", "项目/乙/b.Js", "项目/丙/c.WASM"
	single := func(p string, args ...string) station.ScriptCommand {
		return station.ScriptCommand{Program: p, Args: append([]string{}, args...)}
	}
	for _, tc := range []struct {
		args     []string
		bg       bool
		parallel int
		cmds     []station.ScriptCommand
	}{
		{[]string{a}, false, 1, []station.ScriptCommand{single(a)}},
		{[]string{"--bg", "--bg", b, "--bg", ":::", "", c}, true, 1, []station.ScriptCommand{single(b, "--bg", ":::", "", c)}},
		{[]string{c, "文字", "--并行", "3"}, false, 1, []station.ScriptCommand{single(c, "文字", "--并行", "3")}},
		{[]string{"--并行", "1", "--bg", a, b, c}, true, 1, []station.ScriptCommand{single(a), single(b), single(c)}},
		{[]string{a, b, "--并行", "16"}, false, 16, []station.ScriptCommand{single(a), single(b)}},
		{[]string{"--bg", a, "", ":::", c, "-", "--并行", "2"}, true, 2, []station.ScriptCommand{single(a, ""), single(c, "-")}},
		{[]string{"--并行", "2", a, ":::", c, "--并行", "3"}, false, 2, []station.ScriptCommand{single(a), single(c, "--并行", "3")}},
		{[]string{a, "\\u2028", "\u2028", "\\\u2029", "\"&<>"}, false, 1, []station.ScriptCommand{single(a, "\\u2028", "\u2028", "\\\u2029", "\"&<>")}},
	} {
		args := append([]string{}, tc.args...)
		got, bg, err := pcScriptRequest(tc.args)
		if err != nil || bg != tc.bg || got.Parallel != tc.parallel || !reflect.DeepEqual(got.Programs, tc.cmds) || !reflect.DeepEqual(tc.args, args) {
			t.Fatalf("%q: %+v %v %v", args, got, bg, err)
		}
	}
}

func TestPCScriptBoundaries(t *testing.T) {
	const a, b = "项目/甲/演示.py", "项目/乙/演示.js"
	for _, bad := range [][]string{
		nil, {"--bg"}, {"--并行"}, {"--并行", "1", a}, {"--并行", "0", a, b}, {"--并行", "01", a, b},
		{"--并行", "+2", a, b}, {"--并行", "17", a, b}, {"--并行", "1", "--并行", "2", a, b},
		{a, ":::", b, ":::", "--并行", "2"}, {"--并行", "2", a, ":::", ":::", b},
		{"a.py"}, {"项目/a.py"}, {"项目/甲/a.txt"}, {"项目/../a.py"}, {"项目/甲/子///a.js"},
		{"/项目/甲/a.py"}, {"项目/甲/CON.py"}, {"项目/甲/LPT².js"}, {"项目/甲/a*.wasm"},
		{"项目/甲 /a.py"}, {"项目/.result-x.tmp/a.py"}, {"项目/x.传输中/a.py"},
		{a, "x\n"}, {a, "x\u0081"}, {a, string([]byte{0xff})}, {a, strings.Repeat("字", 1366)},
		append([]string{a}, make([]string, 65)...),
	} {
		if _, _, err := pcScriptRequest(bad); err == nil {
			t.Fatalf("accepted %.100q", bad)
		}
	}
	max := append([]string{a}, make([]string, 64)...)
	max[64] = strings.Repeat("字", 1365) + "x"
	if _, _, err := pcScriptRequest(max); err != nil {
		t.Fatal(err)
	}
	args := []string{"--并行", "16"}
	for i := range 20 {
		args = append(args, fmt.Sprintf("项目/p%d/a.py", i))
	}
	if _, _, err := pcScriptRequest(args); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pcScriptRequest(append(args, b)); err == nil {
		t.Fatal("21 programs accepted")
	}
	args = []string{"--并行", "1"}
	for i := range 4 {
		if i > 0 {
			args = append(args, ":::")
		}
		args = append(args, fmt.Sprintf("项目/p%d/a.py", i))
		for range 64 {
			args = append(args, strings.Repeat("&", 4096))
		}
	}
	if _, _, err := pcScriptRequest(args); err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatal("envelope bound", err)
	}
	if _, _, err := pcScriptRequest(args[:len(args)-1]); err != nil {
		t.Fatal(err)
	}
}

func TestPCScriptFoldedDirectories(t *testing.T) {
	for _, dirs := range [][2]string{
		{"甲", "甲/子"}, {"甲/子", "甲"}, {"Straße", "STRASSE"}, {"İ", "i\u0307"},
		{"Ⱥſ", "ⱥS"}, {"ﬁle", "file"}, {"ὒ", "υ\u0313\u0300"}, {"Σ", "ς"},
	} {
		if _, _, err := pcScriptRequest([]string{"--并行", "2", "项目/" + dirs[0] + "/a.py", "项目/" + dirs[1] + "/b.js"}); err == nil || !strings.Contains(err.Error(), "独立") {
			t.Fatal(dirs, err)
		}
	}
	for _, dirs := range [][2]string{{"甲", "甲乙"}, {"café", "cafe\u0301"}, {"İ", "i"}} {
		if _, _, err := pcScriptRequest([]string{"--并行", "2", "项目/" + dirs[0] + "/a.py", "项目/" + dirs[1] + "/b.js"}); err != nil {
			t.Fatal(dirs, err)
		}
	}
}

func TestPCScriptSummary(t *testing.T) {
	v := station.ScriptResult{Exit: 5, Stdout: "a\tb\n行\u202e\n\n", Stderr: "\u0085\r\n", Error: "\t" + strings.Repeat("文", 200), Written: 1536, Seconds: 1.25, Truncated: true}
	want := "—— 程序的标准输出 ——\na    b\n行?\n—— 程序的标准错误 ——\n??\n退出码 5（?" + strings.Repeat("文", 199) + "），往文件夹里写了 1.5 KB，用时 1.2 秒（输出太长，只显示前面的部分）"
	if got := pcScriptSummary(v); got != want {
		t.Fatal(got)
	}
	if got := pcScriptSummary(station.ScriptResult{}); got != "退出码 0，用时 0.0 秒" {
		t.Fatal(got)
	}
}
