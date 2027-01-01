package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	return runCLIInput(t, "", args...)
}

func runCLIInput(t *testing.T, input string, args ...string) (int, string, string) {
	t.Helper()
	var out, err bytes.Buffer
	c := &cli{in: strings.NewReader(input), out: &out, err: &err, now: func() time.Time { return time.Unix(1_800_000_000, 0) }}
	code := c.run(args)
	return code, out.String(), err.String()
}

func TestDesktopPauseConfirmationAndMarker(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "home")
	t.Setenv("WXBRIDGE_CONTROL_DIR", t.TempDir())
	marker := filepath.Join(dir, "pause")
	run := func(answer string, args ...string) string {
		t.Helper()
		code, out, stderr := runCLIInput(t, answer, append([]string{"--home", dir, "pause"}, args...)...)
		if code != 0 || stderr != "" {
			t.Fatal(code, out, stderr)
		}
		return out
	}
	for _, input := range []string{"", "\n", "按 y 再回车\n", "yes please\n", "Ｙ\n"} {
		out := run(input, "--here")
		if strings.Count(out, "要切到人工") != 1 || !strings.Contains(out, "没有改。微信桥照常自动工作。") {
			t.Fatal(input, out)
		}
		if _, err := os.Lstat(marker); !os.IsNotExist(err) {
			t.Fatal("unconfirmed pause created a marker", err)
		}
	}
	if out := run(" YeS \r\n", "--here", "toggle", "--here"); !strings.Contains(out, "已暂停") ||
		strings.Count(out, "要切到人工") != 1 || strings.Contains(out, "YeS") {
		t.Fatal(out)
	}
	if data, err := os.ReadFile(marker); err != nil || len(data) != 0 {
		t.Fatal(data, err)
	}
	if out := run("", "--here", "status"); strings.Contains(out, "要切到") || !strings.Contains(out, "已暂停") {
		t.Fatal(out)
	}
	if out := run("", "--here"); !strings.Contains(out, "没有改。还是人工模式。") {
		t.Fatal(out)
	}
	if code, out, stderr := runCLI(t, "--home", dir, "status"); code != 0 || !strings.Contains(out, "人工模式") || stderr != "" {
		t.Fatal(code, out, stderr)
	}
	if out := run("好\n", "toggle", "--here"); !strings.Contains(out, "要切到自动") || !strings.Contains(out, "运行中") {
		t.Fatal(out)
	}
	if _, err := os.Lstat(marker); !os.IsNotExist(err) {
		t.Fatal("resume left the marker", err)
	}
	if out := run("", "on", "--here"); strings.Contains(out, "要切到") || !strings.Contains(out, "已暂停") {
		t.Fatal(out)
	}
	if code, _, _ := runCLI(t, "--home", dir, "pause", "on", "--here", "off"); code != 2 {
		t.Fatal("invalid arguments accepted", code)
	}
	if out := run("", "status"); !strings.Contains(out, "已暂停") {
		t.Fatal(out)
	}
}

func TestControlOffBlocksBeforeOpeningHome(t *testing.T) {
	control := t.TempDir()
	t.Setenv("WXBRIDGE_CONTROL_DIR", control)
	if err := os.WriteFile(filepath.Join(control, "off"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "home")
	for _, cmd := range [][]string{{"pause", "--here"}, {"start"}, {"diag", "1"}, {"calibrate", "--input", "missing"}} {
		code, out, stderr := runCLIInput(t, "yes\n", append([]string{"--home", dir}, cmd...)...)
		if code != 3 || out != "" || !strings.Contains(stderr, "已被管理员关闭") {
			t.Fatal(cmd, code, out, stderr)
		}
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Fatal("disabled command opened the home", err)
		}
	}
	for _, cmd := range [][]string{{"version"}, {"status"}, {"worktree", "name:测试 环境"}} {
		if code, out, stderr := runCLI(t, append([]string{"--home", dir}, cmd...)...); code != 0 || out == "" || stderr != "" {
			t.Fatal(cmd, code, out, stderr)
		}
	}
}

func TestWorktreePreservesConfigAndMatchesConnection(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "home")
	store, err := wxbridge.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save("config.json", json.RawMessage(`{"unrelated":9007199254740993,"quote":"inline"}`)); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"name:测试~", "branch:bad name", "path:/home/~tmp"} {
		if code, _, _ := runCLI(t, "--home", dir, "worktree", arg); code != 2 {
			t.Fatal("invalid worktree accepted", arg)
		}
	}
	if code, _, _ := runCLI(t, "--home", dir, "worktree", "branch:feature/测试+1"); code != 0 {
		t.Fatal("valid selector rejected")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil || !bytes.Contains(raw, []byte("9007199254740993")) || !bytes.Contains(raw, []byte(`"quote":"inline"`)) ||
		!bytes.Contains(raw, []byte("branch:feature/测试+1")) {
		t.Fatal(string(raw), err)
	}
}

func TestVersionAndPauseCommands(t *testing.T) {
	dir := t.TempDir() + "-wxbridge"
	if code, out, err := runCLI(t, "version"); code != 0 || out != versionText+"\n" || err != "" {
		t.Fatalf("version code=%d out=%q err=%q", code, out, err)
	}
	if code, out, err := runCLI(t, "--home", dir, "pause", "on"); code != 0 || !strings.Contains(out, "已暂停") || err != "" {
		t.Fatalf("pause on code=%d out=%q err=%q", code, out, err)
	}
	if code, out, err := runCLI(t, "--home", dir, "pause", "status"); code != 0 || !strings.Contains(out, "已暂停") || err != "" {
		t.Fatalf("pause status code=%d out=%q err=%q", code, out, err)
	}
	if code, out, err := runCLI(t, "--home", dir, "pause", "off"); code != 0 || !strings.Contains(out, "运行中") || err != "" {
		t.Fatalf("pause off code=%d out=%q err=%q", code, out, err)
	}
}

func TestStatusReadsOfflineSnapshot(t *testing.T) {
	dir := t.TempDir() + "-wxbridge"
	s, err := wxbridge.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	status := map[string]any{"state": "running", "updatedAt": int64(1_800_000_000), "timing": map[string]any{"read": int64(1)}}
	if err := s.Save("status.json", status); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := runCLI(t, "--home", dir, "status")
	if code != 0 || !strings.Contains(out, "微信桥：运行中") || stderr != "" {
		t.Fatalf("status code=%d out=%q err=%q", code, out, stderr)
	}
}

func TestWrongChatStatusUsesOnlyEnabledPrivateContacts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "home")
	t.Setenv("WXBRIDGE_CONTROL_DIR", t.TempDir())
	for _, tc := range []struct{ snapshot, names string }{
		{`{"contacts":[{"name":"甲"},{"name":"乙","agent":"codex"}],"groups":[{"name":"示例群"}]}`, "甲、乙"},
		{`["甲","乙"]`, "甲、乙"},
		{`{"private":false,"contacts":[{"name":"甲"}]}`, ""},
		{`{"contacts":[{"name":"甲"},{"name":"甲"}]}`, ""},
	} {
		store, err := wxbridge.OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		for file, raw := range map[string]string{
			"status.json":   `{"state":"wrong-chat","updatedAt":1800000000}`,
			"title.json":    `{"title":"候选一\n候选二"}`,
			"contacts.json": tc.snapshot,
		} {
			if err := store.Save(file, json.RawMessage(raw)); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		code, out, stderr := runCLI(t, "--home", dir, "status")
		listed := strings.Contains(out, "名单里是：")
		if code != 0 || stderr != "" || !strings.Contains(out, "候选一 / 候选二") || strings.Contains(out, "示例群") ||
			listed != (tc.names != "") || !strings.Contains(out, tc.names) {
			t.Fatal(tc.snapshot, code, out, stderr)
		}
	}
}

func TestDiagnosticAndWorktreeCommands(t *testing.T) {
	diagDir := t.TempDir() + "-wxbridge"
	code, out, err := runCLI(t, "--home", diagDir, "diag", "1,3,5")
	if code != 0 || err != "" {
		t.Fatalf("diag code=%d out=%q err=%q", code, out, err)
	}
	var got struct {
		Steps   []string `json:"steps"`
		Offline bool     `json:"offline"`
	}
	if json.Unmarshal([]byte(out), &got) != nil || strings.Join(got.Steps, ",") != "env,state,probe" || !got.Offline {
		t.Fatalf("diag result=%q", out)
	}
	store, openErr := wxbridge.OpenStore(diagDir)
	if openErr != nil {
		t.Fatal(openErr)
	}
	var saved map[string]any
	if err := store.Load("diag.json", &saved); err != nil || saved["offline"] != true {
		t.Fatalf("saved diag=%v err=%v", saved, err)
	}
	_ = store.Close()
	dir := t.TempDir() + "-wxbridge"
	if code, out, err := runCLI(t, "--home", dir, "worktree", "path:/home/ws01"); code != 0 || !strings.Contains(out, "已设置") || err != "" {
		t.Fatalf("worktree set code=%d out=%q err=%q", code, out, err)
	}
	if code, out, err := runCLI(t, "--home", dir, "worktree"); code != 0 || strings.TrimSpace(out) != "path:/home/ws01" || err != "" {
		t.Fatalf("worktree get code=%d out=%q err=%q", code, out, err)
	}
	if code, out, err := runCLI(t, "--home", dir, "worktree", "name:共享"); code != 0 || !strings.Contains(out, "name:共享") || err != "" {
		t.Fatalf("unicode worktree code=%d out=%q err=%q", code, out, err)
	}
	if code, _, _ := runCLI(t, "--home", dir, "worktree", "path:/home/../bad"); code == 0 {
		t.Fatal("unsafe worktree accepted")
	}
}

func TestWatchControlOffAndCalibrate(t *testing.T) {
	dir := t.TempDir() + "-wxbridge"
	control := t.TempDir() + "-control"
	if err := os.MkdirAll(control, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(control, "off"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	old := os.Getenv("WXBRIDGE_CONTROL_DIR")
	defer os.Setenv("WXBRIDGE_CONTROL_DIR", old)
	if err := os.Setenv("WXBRIDGE_CONTROL_DIR", control); err != nil {
		t.Fatal(err)
	}
	if code, out, err := runCLI(t, "--home", dir, "watch", "--once"); code != 0 || !strings.Contains(out, "管理员关闭") || err != "" {
		t.Fatalf("watch off code=%d out=%q err=%q", code, out, err)
	}
	if err := os.Remove(filepath.Join(control, "off")); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(t.TempDir(), "calibration.json")
	point := func(x, y int) []wxbridge.CursorPoint {
		track := make([]wxbridge.CursorPoint, 10)
		track[1] = wxbridge.CursorPoint{x, y}
		for i := 2; i < len(track); i++ {
			track[i] = track[1]
		}
		return track
	}
	in := calibrationInput{Window: wxbridge.CalibrationWindow{W: 800, H: 600}, Tracks: [][]wxbridge.CursorPoint{
		point(200, 100), point(100, 200), point(700, 400), point(200, 500), point(50, 50),
	}}
	raw, _ := json.Marshal(in)
	if err := os.WriteFile(input, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if code, out, err := runCLI(t, "--home", dir, "calibrate", "--input", input); code != 0 || !strings.Contains(out, "elapsed_ms") || err != "" {
		t.Fatalf("calibrate code=%d out=%q err=%q", code, out, err)
	}
}
