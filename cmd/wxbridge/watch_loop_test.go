package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

func TestWatchLoopExplicit(t *testing.T) {
	control, home := watchStatusDirs(t)
	if err := os.WriteFile(filepath.Join(control, "contacts.json"), []byte(`{"private":false,"groups":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := runCLI(t, "watch", "--ticks", "1")
	if code != 0 || stderr != "" || !strings.Contains(out, idleReason()) {
		t.Fatalf("watch --ticks 1: %d %q %q", code, out, stderr)
	}
	if _, err := os.Stat(filepath.Join(home, "status.json")); !os.IsNotExist(err) {
		t.Fatal("unexpected heartbeat", err)
	}
}

func TestWatchLoopReload(t *testing.T) {
	control, home := watchStatusDirs(t)
	const empty = `{"private":false,"contacts":[{"name":"旧联系人"}],"groups":[]}`
	const group = `{"private":false,"groups":[{"name":"项目组","self":"助手","members":["小林"]}]}`
	const active = `{"contacts":[{"name":"小陈"}]}`
	const heartbeat = `{"state":"running","updatedAt":1800000000}`
	watchStatusSave(t, home, map[string]string{"status.json": heartbeat})
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(control, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("contacts.json", empty)
	write("mode.json", `{"mode":"manual","seq":1}`)
	var out, stderr bytes.Buffer
	now := time.Unix(1_800_000_000, 0)
	check := func(phase string, generation uint64, workerExit, seq int, paused bool) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(home, "watch.json"))
		var step wxbridge.ControlStep
		if err != nil || json.Unmarshal(raw, &step) != nil || step.Phase != phase ||
			step.Generation != generation || step.WorkerExit != workerExit || step.Code != 0 {
			t.Fatalf("unexpected observation %s at %v: %v", raw, now, err)
		}
		for _, private := range []string{"旧联系人", "小陈", "项目组", "小林", "updatedAt", "signature"} {
			if strings.Contains(string(raw), private) || strings.Contains(out.String(), private) {
				t.Fatal("unexpected private data or heartbeat")
			}
		}
		r, err := os.ReadFile(filepath.Join(home, "modeseq.json"))
		var v struct{ Seq int }
		if seq == 0 && !os.IsNotExist(err) || seq > 0 && (err != nil || json.Unmarshal(r, &v) != nil || v.Seq != seq) {
			t.Fatalf("expected receipt %d, got %s at %v: %v", seq, r, now, err)
		}
		if _, err := os.Stat(filepath.Join(home, "pause")); paused && err != nil || !paused && !os.IsNotExist(err) {
			t.Fatal("unexpected mode", paused, err)
		}
	}
	cmd := cli{now: func() time.Time { return now }, out: &out, err: &stderr}
	cmd.sleep = func(d time.Duration) {
		sec := now.Unix() - 1_800_000_000
		if sec >= 10 && sec < 40 && d != time.Second || (sec < 10 || sec >= 40) && d != 5*time.Second {
			t.Fatal("unexpected deadline", sec, d)
		}
		switch sec {
		case 0:
			check("no-peers", 1, 0, 0, false)
			if got := watchStatusCLI(t, "status"); !strings.Contains(got, idleReason()) {
				t.Fatal(got)
			}
			write("contacts.json", group)
			for _, args := range [][]string{{"start"}, {"watch", "--once"}, {"watch", "--ticks", "3"}} {
				if got := watchStatusCLI(t, args...); !strings.Contains(got, "未重复启动") {
					t.Fatal(args, got)
				}
			}
			check("no-peers", 1, 0, 0, false)
		case 5:
			check("restart", 1, 4, 0, false)
			// The launch must use this newer private roster, not the
			// intermediate group observed at the time of the exit.
			write("contacts.json", active)
		case 10:
			check("running", 2, 0, 1, true)
			watchStatusCLI(t, "pause", "off")
		case 11:
			check("running", 2, 0, 1, false)
		case 39:
			check("running", 2, 0, 1, false)
			write("contacts.json", empty)
			write("mode.json", `{"mode":"manual","seq":2}`)
		case 40:
			// An active worker applies the current request before
			// detecting the roster change. Idle workers never apply it.
			check("restart", 2, 4, 2, true)
			write("mode.json", `{"mode":"auto","seq":3}`)
		case 45:
			check("no-peers", 3, 0, 2, true)
			write("off", "")
		case 50:
			check("off", 3, 3, 2, true)
			write("contacts.json", group)
		case 55:
			check("off", 3, 3, 2, true)
			if err := os.Remove(filepath.Join(control, "off")); err != nil {
				t.Fatal(err)
			}
		}
		now = now.Add(d)
	}
	if code := cmd.run([]string{"watch", "--ticks", "37"}); code != 0 || stderr.Len() != 0 {
		t.Fatalf("code %d: %s %s", code, out.String(), stderr.String())
	}
	check("running", 4, 0, 3, false)
	if now.Unix() != 1_800_000_060 || strings.Count(out.String(), "名单变化") != 2 ||
		strings.Count(out.String(), "管理员关闭") != 1 || strings.Count(out.String(), idleReason()) != 2 {
		t.Fatal(now, out.String())
	}
	if b, err := os.ReadFile(filepath.Join(home, "status.json")); err != nil || string(b) != heartbeat {
		t.Fatal("changed original heartbeat", err)
	}
	if got := watchStatusCLI(t, "start"); !strings.Contains(got, "已启动一轮") {
		t.Fatal("lock not released", got)
	}
}

func TestWatchLoopInvalid(t *testing.T) {
	control, home := watchStatusDirs(t)
	for _, args := range [][]string{
		{"watch", "--ticks"}, {"watch", "--ticks", "0"}, {"watch", "--ticks", "3601"},
		{"watch", "--ticks", "x"}, {"watch", "--ticks", "2", "--once"}, {"start", "--ticks", "1"},
	} {
		if code, _, _ := runCLI(t, args...); code != 2 {
			t.Fatal(args, code)
		}
	}
	for _, dir := range []string{"", "relative", home} {
		t.Setenv("WXBRIDGE_CONTROL_DIR", dir)
		if code, _, _ := runCLI(t, "watch", "--ticks", "1"); code != 2 {
			t.Fatal(dir, code)
		}
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("created state after invalid arguments", err)
	}
	t.Setenv("WXBRIDGE_CONTROL_DIR", control)
	t.Setenv("WXBRIDGE_HOME", "")
	if code, _, _ := runCLI(t, "watch", "--ticks", "1"); code != 2 {
		t.Fatal("implicit home", code)
	}
	t.Setenv("WXBRIDGE_HOME", home)
	if err := os.WriteFile(filepath.Join(control, "contacts.json"), []byte(`{"contacts":`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(control, "mode.json"), []byte(`{"mode":"manual","seq":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := runCLI(t, "watch", "--ticks", "1"); code != 1 {
		t.Fatal("malformed control", code)
	}
	for _, key := range []string{"pause", "modeseq.json", "status.json", "watch.json"} {
		if _, err := os.Stat(filepath.Join(home, key)); !os.IsNotExist(err) {
			t.Fatal(key, err)
		}
	}
}

func TestWatchLoopProcessReopen(t *testing.T) {
	const helper = "WXBRIDGE_TEST_WATCH_LOOP_CHILD"
	if os.Getenv(helper) == "private" {
		// This instance is only the test binary in the parent's temporary
		// directory. Do not touch a path until the parent answers.
		wd, err := os.Getwd()
		if err != nil || filepath.Join(wd, "home") != os.Getenv("WXBRIDGE_HOME") ||
			filepath.Join(wd, "control") != os.Getenv("WXBRIDGE_CONTROL_DIR") {
			t.Fatal("wrong child directories")
		}
		handshake := func(say, want string) {
			t.Helper()
			if _, err := io.WriteString(os.Stdout, say); err != nil {
				t.Fatal(err)
			}
			b := make([]byte, len(want))
			if _, err := io.ReadFull(os.Stdin, b); err != nil || string(b) != want {
				t.Fatal("missing parent response")
			}
		}
		handshake("ready", "start")
		c := cli{out: io.Discard, err: os.Stderr, now: time.Now, sleep: func(time.Duration) {
			handshake("held", "exit")
			os.Exit(0) // bypass deferred closes, without sending a signal
		}}
		t.Fatal("no watch interval", c.run([]string{"watch", "--ticks", "2"}))
	}
	dir := t.TempDir()
	home, control := filepath.Join(dir, "home"), filepath.Join(dir, "control")
	if err := os.Mkdir(control, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WXBRIDGE_CONTROL_DIR", control)
	t.Setenv("WXBRIDGE_HOME", home)
	if err := os.WriteFile(filepath.Join(control, "mode.json"), []byte(`{"mode":"manual","seq":7}`), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestWatchLoopProcessReopen$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), helper+"=private")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Close()
		if cmd.ProcessState == nil {
			cmd.Wait()
		}
	}()
	expect := func(want string) {
		t.Helper()
		b := make([]byte, len(want))
		if _, err := io.ReadFull(out, b); err != nil || string(b) != want {
			t.Fatal("missing child response", string(b), err)
		}
	}
	expect("ready")
	if _, err := io.WriteString(in, "start"); err != nil {
		t.Fatal(err)
	}
	expect("held")
	if got := watchStatusCLI(t, "pause", "status"); !strings.Contains(got, "已暂停") {
		t.Fatal(got)
	}
	watchStatusCLI(t, "pause", "off")
	if got := watchStatusCLI(t, "start"); !strings.Contains(got, "未重复启动") {
		t.Fatal(got)
	}
	if _, err := io.WriteString(in, "exit"); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if got := watchStatusCLI(t, "watch", "--ticks", "1"); !strings.Contains(got, "已启动第 1 轮") {
		t.Fatal(got)
	}
	if got := watchStatusCLI(t, "pause", "status"); !strings.Contains(got, "运行中") {
		t.Fatal("stale request overrode manual action after exit", got)
	}
	if b, err := os.ReadFile(filepath.Join(home, "modeseq.json")); err != nil || string(b) != "{\n \"seq\": 7\n}" {
		t.Fatal("receipt changed", string(b), err)
	}
}

func TestWatchLoopStoreContention(t *testing.T) {
	for _, tc := range []struct {
		name string
		busy time.Duration
		code int
	}{
		{"recovers", 350 * time.Millisecond, 0},
		{"saturated", 2 * time.Second, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control, home := watchStatusDirs(t)
			var out, stderr bytes.Buffer
			now := time.Unix(1800000000, 0)
			var elapsed time.Duration
			var writer *wxbridge.Store
			var observations, retries int
			c := cli{out: &out, err: &stderr, now: func() time.Time { observations++; return now }}
			c.sleep = func(d time.Duration) {
				now = now.Add(d)
				if writer == nil {
					if d != time.Second {
						t.Fatal("unexpected observation delay", d)
					}
					var err error
					writer, err = wxbridge.OpenStore(home)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { writer.Close() })
					if err = os.WriteFile(filepath.Join(control, "mode.json"), []byte(`{"mode":"manual","seq":2}`), 0600); err != nil {
						t.Fatal(err)
					}
					return
				}
				if attempts := retries + 1; attempts > 20 || d != 50*time.Millisecond {
					t.Fatal("unbounded writer wait", attempts, d)
				}
				retries++
				elapsed += d
				if duplicate, err := writer.StartControlWatch(control); duplicate != nil || !errors.Is(err, wxbridge.ErrDesktopProcessBusy) {
					t.Fatal("watch lock released during writer wait", duplicate, err)
				}
				if elapsed >= tc.busy {
					if err := writer.Close(); err != nil {
						t.Fatal(err)
					}
					if got := watchStatusCLI(t, "start"); !strings.Contains(got, "未重复启动") {
						t.Fatal(got)
					}
				}
			}
			got := c.run([]string{"watch", "--ticks", "2"})
			if got != tc.code || elapsed != min(tc.busy, time.Second) {
				t.Fatal("unexpected retry timeline", got, elapsed, out.String(), stderr.String())
			}
			if tc.code == 0 {
				if observations != 2 || stderr.Len() != 0 || !strings.Contains(out.String(), "完成 2 次观察") {
					t.Fatal(observations, out.String(), stderr.String())
				}
				var receipt struct{ Seq int }
				if raw, err := os.ReadFile(filepath.Join(home, "modeseq.json")); err != nil || json.Unmarshal(raw, &receipt) != nil || receipt.Seq != 2 {
					t.Fatal("missing pending request", string(raw), err)
				}
			} else {
				if observations != 1 || retries != 20 || stderr.Len() == 0 {
					t.Fatal(observations, retries, stderr.String())
				}
				if _, err := os.Stat(filepath.Join(home, "modeseq.json")); !os.IsNotExist(err) {
					t.Fatal("consumed a blocked request", err)
				}
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if got := watchStatusCLI(t, "watch", "--once"); strings.Contains(got, "未重复启动") {
				t.Fatal("watch lock still held after exit")
			}
		})
	}
}

func TestWatchLoopMovedHome(t *testing.T) {
	_, home := watchStatusDirs(t)
	moved := home + "-moved"
	now := time.Unix(1800000000, 0)
	var stderr bytes.Buffer
	c := cli{out: io.Discard, err: &stderr, now: func() time.Time { return now }, sleep: func(d time.Duration) {
		now = now.Add(d)
		if err := os.Rename(home, moved); err != nil {
			if runtime.GOOS == "windows" && errors.Is(err, os.ErrPermission) {
				t.Skipf("Windows keeps the directory in use while watch.lock is open: %v", err)
			}
			t.Fatal(err)
		}
	}}
	if code := c.run([]string{"watch", "--ticks", "2"}); code != 1 || stderr.Len() == 0 {
		t.Fatal(code, stderr.String())
	}
	if _, err := os.Lstat(home); !os.IsNotExist(err) {
		t.Fatal("watcher recreated the moved home", err)
	}
	if _, err := os.Stat(filepath.Join(moved, "watch.json")); err != nil {
		t.Fatal(err)
	}
}
