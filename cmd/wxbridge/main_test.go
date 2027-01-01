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
	var out, err bytes.Buffer
	c := &cli{out: &out, err: &err, now: func() time.Time { return time.Unix(1_800_000_000, 0) }}
	code := c.run(args)
	return code, out.String(), err.String()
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
