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

// Exercise the bounded CLI, including a failed restart and an explicit
// retry. The synthetic send queue is an unchanged sentinel, never replayed.
func TestWatchLoopPartialRosterRecovery(t *testing.T) {
	control, home := watchStatusDirs(t)
	saved := map[string]string{
		"status.json":   `{"state":"wrong-chat","updatedAt":1800000000}`,
		"title.json":    `{"title":"旧标题"}`,
		"contacts.json": `["历史联系人"]`,
		"sendq.json":    `[{"to":"甲联系人","text":"原待发文本"}]`,
	}
	watchStatusSave(t, home, saved)
	write := func(file, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(control, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	inspect := func(phase string, seq int, paused bool) {
		t.Helper()
		var step wxbridge.ControlStep
		raw, err := os.ReadFile(filepath.Join(home, "watch.json"))
		wantExit := 0
		if phase == "restart" {
			wantExit = 4
		}
		if err != nil || json.Unmarshal(raw, &step) != nil || step.Phase != phase || step.WorkerExit != wantExit {
			t.Fatal("unexpected observation", string(raw), err)
		}
		var receipt struct{ Seq int }
		raw, err = os.ReadFile(filepath.Join(home, "modeseq.json"))
		if err != nil || json.Unmarshal(raw, &receipt) != nil || receipt.Seq != seq {
			t.Fatal("unexpected mode receipt", string(raw), err)
		}
		if _, err := os.Stat(filepath.Join(home, "pause")); paused && err != nil || !paused && !os.IsNotExist(err) {
			t.Fatal("unexpected pause", err)
		}
	}
	hide := func() {
		t.Helper()
		got := watchStatusCLI(t, "status")
		for _, private := range []string{"甲联系人", "历史联系人", "旧标题", "原待发文本"} {
			if strings.Contains(got, private) {
				t.Fatal("stale roster in status", got)
			}
		}
	}
	const partial = `{"contacts":[{"name":"半写`
	write("contacts.json", `{"contacts":[{"name":"甲联系人"}]}`)
	var out, stderr bytes.Buffer
	now := time.Unix(1_800_000_000, 0)
	cmd := cli{now: func() time.Time { return now }, out: &out, err: &stderr}
	cmd.sleep = func(d time.Duration) {
		sec := now.Unix() - 1_800_000_000
		if sec < 30 && d != time.Second || sec >= 30 && d != 5*time.Second {
			t.Fatal("unexpected wait", sec, d)
		}
		switch sec {
		case 0:
			write("contacts.json", partial)
			write("mode.json", `{"mode":"manual","seq":1}`)
		case 1:
			inspect("running", 1, true)
			hide()
		case 29:
			write("mode.json", `{"mode":"auto","seq":2}`)
		case 30:
			inspect("restart", 2, false)
			write("mode.json", `{"mode":"manual","seq":3}`)
		case 35:
			inspect("no-peers", 2, false)
			hide()
			write("contacts.json", partial)
		case 40:
			inspect("restart", 2, false)
			write("contacts.json", `{"contacts":[{"name":"乙联系人"}]}`)
			write("mode.json", `{"mode":"manual","seq":4}`)
		}
		now = now.Add(d)
	}
	if code := cmd.run([]string{"watch", "--ticks", "32"}); code != 1 || stderr.Len() == 0 || now.Unix() != 1_800_000_035 {
		t.Fatalf("persistent partial write: %d at %v: %s %s", code, now, out.String(), stderr.String())
	}
	inspect("restart", 2, false)
	hide()
	// Explicitly removing private access must not revive the historical
	// private contact. Only the latest request can apply on a later launch.
	write("contacts.json", `{"private":false,"contacts":[{"name":"甲联系人"}]}`)
	stderr.Reset()
	if code := cmd.run([]string{"watch", "--ticks", "3"}); code != 0 || stderr.Len() != 0 || now.Unix() != 1_800_000_045 {
		t.Fatalf("retry: %d at %v: %s %s", code, now, out.String(), stderr.String())
	}
	inspect("running", 4, true)
	if got := watchStatusCLI(t, "status"); !strings.Contains(got, "名单里是：乙联系人") || strings.Contains(got, "甲联系人") || strings.Contains(got, "历史联系人") {
		t.Fatal(got)
	}
	for file, text := range saved {
		raw, err := os.ReadFile(filepath.Join(home, file))
		if err != nil || string(raw) != text {
			t.Fatal("changed saved record", file, err)
		}
	}
}
