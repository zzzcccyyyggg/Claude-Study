package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

func watchStatusDirs(t *testing.T) (string, string) {
	t.Helper()
	control, home := t.TempDir(), filepath.Join(t.TempDir(), "bridge")
	if err := os.Chmod(control, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WXBRIDGE_CONTROL_DIR", control)
	t.Setenv("WXBRIDGE_HOME", home)
	return control, home
}

func watchStatusCLI(t *testing.T, args ...string) string {
	t.Helper()
	code, out, stderr := runCLI(t, args...)
	if code != 0 || stderr != "" {
		t.Fatal(args, code, out, stderr)
	}
	return out
}

func watchStatusSave(t *testing.T, home string, records map[string]string) {
	t.Helper()
	s, err := wxbridge.OpenStore(home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for file, raw := range records {
		if err := s.Save(file, json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWatchStatusControlRoster(t *testing.T) {
	control, home := watchStatusDirs(t)
	leaf := filepath.Join(control, "contacts.json")
	watchStatusSave(t, home, map[string]string{
		"status.json":   `{"state":"wrong-chat","updatedAt":1800000000}`,
		"title.json":    `{"title":"页面标题"}`,
		"contacts.json": `["旧名单"]`,
	})
	check := func(names string) {
		t.Helper()
		out := watchStatusCLI(t, "status")
		if !strings.Contains(out, "切不到主控") || strings.Contains(out, "私聊已关") || strings.Contains(out, "示例群") ||
			strings.Contains(out, "名单里是：") != (names != "") ||
			strings.Contains(out, "页面标题") != (names != "") ||
			strings.Contains(out, "旧名单") != (names == "旧名单") ||
			names != "" && !strings.Contains(out, "名单里是："+names) {
			t.Fatal(names, out)
		}
	}
	check("旧名单")
	for _, tc := range []struct{ raw, names string }{
		{`{"contacts":[{"name":"新乙"},{"name":"新甲"}],"groups":[{"name":"示例群","self":"助手","members":["张三"]}]}`, "新乙、新甲"},
		{`{"contacts":[{"name":"新乙"},{"name":"新甲"}],"groups":[{"name":"示例群","self":"助手","members":["张三","＠张三"]}]}`, "新乙、新甲"},
		{`{"private":false,"contacts":[{"name":"私聊已关"}],"groups":[{"name":"示例群","self":"助手","members":["张三","@张三"]}]}`, ""},
		{`{"private":false,"contacts":[{"name":"私聊已关"}],"groups":[{"name":"示例群","self":"助手","members":["张三"]}]}`, ""},
		{`{"private":false,"group":false,"contacts":[{"name":"私聊已关"}]}`, ""},
		{`{"private":"false","contacts":[{"name":"私聊已关"}]}`, ""},
		{`{"Private":false,"contacts":[{"name":"私聊已关"}]}`, ""},
		{`{"contacts":[{"name":"重复"},{"name":"重复"}]}`, ""},
		{`{"contacts":[{"name":"错误","agent":"unknown"}]}`, ""},
		{`{"contacts":`, ""},
		{`["旧名单"]`, ""},
		{"", ""},
		{`{"contacts":[{"name":"私聊已关"}]}` + strings.Repeat(" ", 16384), ""},
	} {
		if err := os.WriteFile(leaf, []byte(tc.raw), 0600); err != nil {
			t.Fatal(err)
		}
		check(tc.names)
	}
	if err := os.Remove(leaf); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(leaf, 0700); err != nil {
		t.Fatal(err)
	}
	check("")
	t.Setenv("WXBRIDGE_CONTROL_DIR", leaf+string(filepath.Separator)+"missing")
	check("")
	t.Setenv("WXBRIDGE_CONTROL_DIR", home)
	check("")
	t.Setenv("WXBRIDGE_CONTROL_DIR", control)
	if err := os.WriteFile(filepath.Join(control, "off"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if out := watchStatusCLI(t, "status"); !strings.Contains(out, "管理员关闭") || strings.Contains(out, "页面标题") || strings.Contains(out, "旧名单") {
		t.Fatal(out)
	}
}

func TestWatchStatusNoPeers(t *testing.T) {
	control, home := watchStatusDirs(t)
	leaf := filepath.Join(control, "contacts.json")
	write := func(raw string) {
		t.Helper()
		if err := os.WriteFile(leaf, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	reason := wxbridge.ConnectionText("no-peers")
	write(`{"private":false,"contacts":[{"name":"原主控"}],"groups":[]}`)
	// A valid empty list must be detected without a mode request.
	watchStatusCLI(t, "pause", "on")
	if out := watchStatusCLI(t, "watch", "--once"); !strings.Contains(out, reason) || strings.Contains(out, "原主控") {
		t.Fatal(out)
	}
	if out := watchStatusCLI(t, "status"); !strings.Contains(out, reason) || !strings.Contains(out, "人工模式") ||
		strings.Contains(out, "从没写过") || strings.Contains(out, "运行中") || strings.Contains(out, "原主控") {
		t.Fatal(out)
	}
	heartbeat := filepath.Join(home, "status.json")
	if _, err := os.Stat(heartbeat); !os.IsNotExist(err) {
		t.Fatal("invented heartbeat", err)
	}
	last, err := os.ReadFile(filepath.Join(home, "watch.json"))
	if err != nil || !bytes.Contains(last, []byte(`"phase":"no-peers"`)) || bytes.Contains(last, []byte("updatedAt")) || bytes.Contains(last, []byte("原主控")) {
		t.Fatal(string(last), err)
	}
	write(`{"private":false,"groups":[{"name":"项目组","self":"助手","members":["张三"]}]}`)
	if out := watchStatusCLI(t, "status"); strings.Contains(out, reason) {
		t.Fatal("stale watch reason", out)
	}
	for _, raw := range []string{`{"private":false,"groups":null}`, `{"private":false,"groups":[{}]}`, `{"private":false,"groups":`} {
		write(raw)
		if out := watchStatusCLI(t, "watch"); strings.Contains(out, reason) {
			t.Fatal("unverified empty roster", out)
		}
		if out := watchStatusCLI(t, "status"); strings.Contains(out, reason) {
			t.Fatal("unverified empty roster", out)
		}
	}
	write(`{"private":false,"group":false,"contacts":[]}`)
	watchStatusSave(t, home, map[string]string{"status.json": `{"state":"no-window","updatedAt":1800000000}`})
	before, err := os.ReadFile(heartbeat)
	if err != nil {
		t.Fatal(err)
	}
	watchStatusCLI(t, "watch", "--once")
	if out := watchStatusCLI(t, "status"); !strings.Contains(out, "找不到微信窗口") || strings.Contains(out, reason) {
		t.Fatal(out)
	}
	if after, err := os.ReadFile(heartbeat); err != nil || !bytes.Equal(after, before) {
		t.Fatal("overwrote current observation")
	}
}

func TestWatchStatusRunningAfterIdleWatch(t *testing.T) {
	control, home := watchStatusDirs(t)
	const empty = `{"private":false,"contacts":[{"name":"旧主控"}],"groups":[]}`
	const active = `{"contacts":[{"name":"甲"}]}`
	const observed = `{"state":"running","updatedAt":1799999910}` // Exactly 90 seconds old.
	write := func(raw string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(control, "contacts.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(idle bool) {
		t.Helper()
		out := watchStatusCLI(t, "status")
		if strings.Contains(out, idleReason()) != idle || strings.Contains(out, "主控发 /桥") == idle ||
			strings.Contains(out, "旧主控") || idle && strings.Contains(out, "运行中") {
			t.Fatalf("idle=%t: %s", idle, out)
		}
	}
	write(empty)
	watchStatusSave(t, home, map[string]string{"status.json": observed})
	check(false) // No watch result yet.
	watchStatusCLI(t, "watch", "--once")
	check(true)
	check(true)
	write(`{"private":false,"groups":null}`)
	check(false) // An unreadable group list cannot establish an empty roster.
	write(active)
	check(false) // Current roster overrides an old idle observation.
	watchStatusCLI(t, "watch", "--once")
	write(empty)
	check(false) // The latest watch still had peers.
	watchStatusCLI(t, "watch", "--once")
	check(true)
	if got, err := os.ReadFile(filepath.Join(home, "status.json")); err != nil || string(got) != observed {
		t.Fatal("status snapshot changed", string(got), err)
	}
	// A recent diagnostic remains authoritative even with an empty roster.
	for _, state := range []string{"no-window", "logged-out", "paused", "wrong-chat", "diag", "not-ready", "starting"} {
		status := `{"state":"` + state + `","updatedAt":1800000000}`
		watchStatusSave(t, home, map[string]string{"status.json": status})
		write(active)
		want := watchStatusCLI(t, "status")
		write(empty)
		if out := watchStatusCLI(t, "status"); out != want || strings.Contains(out, idleReason()) {
			t.Fatal(state, out, want)
		}
	}
}

func TestWatchStatusReadOnly(t *testing.T) {
	control, home := watchStatusDirs(t)
	watchStatusSave(t, home, map[string]string{
		"status.json":   `{"state":"wrong-chat","updatedAt":1799996400}`,
		"title.json":    `{"title":"旧标题"}`,
		"contacts.json": `["旧名单"]`,
	})
	heartbeat := filepath.Join(home, "status.json")
	before, err := os.ReadFile(heartbeat)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(control, "mode.json"), []byte(`{"mode":"manual","seq":2}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		roster string
		idle   bool
	}{
		{`{"private":false,"groups":[]}`, true},
		{`{"private":false,"groups":[{"name":"项目组","self":"助手","members":["张三"]}]}`, false},
	} {
		if err := os.WriteFile(filepath.Join(control, "contacts.json"), []byte(tc.roster), 0600); err != nil {
			t.Fatal(err)
		}
		out := watchStatusCLI(t, "status")
		if strings.Contains(out, wxbridge.ConnectionText("no-peers")) != tc.idle || !strings.Contains(out, "状态停在 60 分钟前") ||
			strings.Contains(out, "旧标题") || strings.Contains(out, "旧名单") || strings.Contains(out, "人工模式") {
			t.Fatal(out)
		}
		for _, name := range []string{"modeseq.json", "pause", "watch.json"} {
			if _, err := os.Stat(filepath.Join(home, name)); !os.IsNotExist(err) {
				t.Fatal("status wrote", name, err)
			}
		}
	}
	if after, err := os.ReadFile(heartbeat); err != nil || !bytes.Equal(after, before) {
		t.Fatal("changed a stale observation")
	}
	watchStatusCLI(t, "watch", "--once")
	if out := watchStatusCLI(t, "pause", "status"); !strings.Contains(out, "已暂停") {
		t.Fatal("pending request was lost", out)
	}
}
