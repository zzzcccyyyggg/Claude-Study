package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wscompute/workspace"
	"wscompute/wxbridge"
)

func TestWatchModePrivateWithInvalidGroup(t *testing.T) {
	// The manager preserves both spellings. The worker strips @ before
	// checking duplicates, which invalidates the groups but not the contact.
	manager := workspace.New()
	work, err := manager.Create(workspace.CreateRequest{User: "lab_work"})
	if err != nil {
		t.Fatal(err)
	}
	comm, err := manager.Create(workspace.CreateRequest{Role: workspace.Comm, Target: work.ID, User: "lab_comm", Contact: "甲"})
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"contacts":[{"name":"甲"}],"groups":[{"name":"项目组","self":"助手","members":["张三","@张三"]}]}`)
	if err := manager.SetContactsJSON(comm.ID, raw); err != nil {
		t.Fatal(err)
	}
	files, err := manager.NativeControl(comm.ID)
	if err != nil {
		t.Fatal(err)
	}
	control, home := watchStatusDirs(t)
	write := func(name string, value []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(control, name), value, 0600); err != nil {
			t.Fatal(err)
		}
	}
	roster := files["contacts.json"]
	request, err := workspace.NativeMode("manual", 1)
	if err != nil {
		t.Fatal(err)
	}
	write("contacts.json", roster)
	write("mode.json", request)
	check := func(want string) {
		t.Helper()
		if out := watchStatusCLI(t, "watch", "--once"); strings.Contains(out, wxbridge.ConnectionText("no-peers")) {
			t.Fatal(out)
		}
		if out := watchStatusCLI(t, "pause", "status"); !strings.Contains(out, want) {
			t.Fatal(out)
		}
		if receipt, err := os.ReadFile(filepath.Join(home, "modeseq.json")); err != nil || string(receipt) != "{\n \"seq\": 1\n}" {
			t.Fatal("receipt", string(receipt), err)
		}
	}
	check("已暂停")
	watchStatusCLI(t, "pause", "off")
	check("运行中")
	for name, value := range map[string][]byte{"contacts.json": roster, "mode.json": request} {
		if got, err := os.ReadFile(filepath.Join(control, name)); err != nil || string(got) != string(value) {
			t.Fatal("control file changed", name, err)
		}
	}
}

func TestWatchModeRequest(t *testing.T) {
	root := t.TempDir()
	tree, err := wxbridge.OpenModeTree(filepath.Join(root, "fixture"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tree.Close() })
	home := filepath.Join(root, "bridge")
	control := filepath.Join(root, "fixture", "etc", "workspace-mgr", "wxbridge", "ws02")
	t.Setenv("WXBRIDGE_CONTROL_DIR", control)
	request := func(mode string, seq int64) {
		t.Helper()
		if err := tree.Request("ws02", mode, seq); err != nil {
			t.Fatal(err)
		}
	}
	command := func(want string, args ...string) {
		t.Helper()
		code, out, err := runCLI(t, append([]string{"--home", home}, args...)...)
		if code != 0 || err != "" || !strings.Contains(out, want) {
			t.Fatalf("%v: %d %q %q", args, code, out, err)
		}
	}
	receipt := func(want string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(home, "modeseq.json"))
		if want == "" {
			if !os.IsNotExist(err) {
				t.Fatal("unexpected sequence", err)
			}
			return
		}
		if err != nil || string(raw) != "{\n \"seq\": "+want+"\n}" {
			t.Fatal("wrong sequence", string(raw), err)
		}
	}
	request("manual", 0)
	command("运行中", "pause", "status")
	receipt("")
	command("已启动一轮", "watch", "--once")
	command("已暂停", "pause", "status")
	receipt("0")
	// A local override survives the same control request on a new invocation.
	command("运行中", "pause", "off")
	command("已启动一轮", "watch")
	command("运行中", "pause", "status")
	receipt("0")

	request("manual", 5)
	command("已启动一轮", "start")
	command("已暂停", "pause", "status")
	receipt("5")
	for _, seq := range []int64{5, 4} {
		request("auto", seq)
		command("已启动一轮", "watch", "--once")
		command("已暂停", "pause", "status")
		receipt("5")
	}
	request("auto", 6)
	off := filepath.Join(control, "off")
	if err := os.WriteFile(off, nil, 0600); err != nil {
		t.Fatal(err)
	}
	command("管理员关闭", "watch", "--once")
	receipt("5")
	if err := os.Remove(off); err != nil {
		t.Fatal(err)
	}
	command("已暂停", "pause", "status")
	t.Setenv("WXBRIDGE_HOME", home)
	if code, out, err := runCLI(t); code != 0 || !strings.Contains(out, "已启动一轮") || err != "" {
		t.Fatal(code, out, err)
	}
	command("运行中", "pause", "status")
	receipt("6")
	if mode, seq, ok := tree.ReadRequest("ws02"); !ok || mode != "auto" || seq != 6 {
		t.Fatal("changed the management input")
	}
	if entries, err := os.ReadDir(control); err != nil || len(entries) != 1 || entries[0].Name() != "mode.json" {
		t.Fatal("unexpected control writes")
	}
}

func TestWatchModeIgnoresInvalidInput(t *testing.T) {
	control, home := t.TempDir(), filepath.Join(t.TempDir(), "bridge")
	if err := os.Chmod(control, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WXBRIDGE_CONTROL_DIR", control)
	for _, raw := range []string{
		`{"mode":"manual","seq":false}`, `{"mode":"manual","seq":"1"}`, `{"mode":"manual","seq":1.0}`,
		`{"mode":"manual","seq":-1}`, `{"mode":"manual","seq":9223372036854775808}`, `{"mode":"manual","Seq":5}`,
		`{"mode":"paused","seq":3}`, `{"mode":"manual","seq":`, `{"mode":"manual","seq":8}` + strings.Repeat(" ", 4096),
	} {
		if err := os.WriteFile(filepath.Join(control, "mode.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if code, out, err := runCLI(t, "--home", home, "watch", "--once"); code != 0 || err != "" || !strings.Contains(out, "已启动一轮") {
			t.Fatal(code, out, err)
		}
		for _, file := range []string{"pause", "modeseq.json"} {
			if _, err := os.Stat(filepath.Join(home, file)); !os.IsNotExist(err) {
				t.Fatalf("unexpected %s for malformed control", file)
			}
		}
	}
}

func TestWatchModeIdleGroupRoster(t *testing.T) {
	control, home := t.TempDir(), filepath.Join(t.TempDir(), "bridge")
	t.Setenv("WXBRIDGE_CONTROL_DIR", control)
	if err := os.Chmod(control, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(control, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		if code, _, err := runCLI(t, "--home", home, "watch", "--once"); code != 0 || err != "" {
			t.Fatal(code, err)
		}
		if code, out, err := runCLI(t, "--home", home, "pause", "status"); code != 0 || err != "" || !strings.Contains(out, want) {
			t.Fatal(code, out, err)
		}
	}
	write("mode.json", `{"mode":"manual","seq":1}`)
	write("contacts.json", `{"private":false,"contacts":[{"name":"旧主控"}],"groups":[]}`)
	check("运行中")
	if _, err := os.Stat(filepath.Join(home, "modeseq.json")); !os.IsNotExist(err) {
		t.Fatal("idle loop consumed a pending request")
	}
	write("contacts.json", `{"private":false,"contacts":[],"groups":[{"name":"项目组","self":"助手","members":["张三"]}]}`)
	check("已暂停")
}
