package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/vmproto"
)

func cursorCommand(t *testing.T, root string, replies []proto.Msg, args ...string) (int, string, string, []int64) {
	t.Helper()
	f := &pcFixture{t: t, replies: replies}
	dial := func(route string) (*client, error) {
		c, err := f.dial(route)
		c.outputRoot = root
		return c, err
	}
	code, out, diag := toolConsole(t, func() error {
		return runWithInventory(args, dial, dial, func(string) *stationCatalog { return nil })
	})
	var offsets []int64
	for _, call := range f.verify() {
		if call["path"] != defaultGate {
			t.Fatalf("changed station: %v", call)
		}
		if call["t"] != "exec.read" {
			if args[0] == "wait" || (call["t"] != "status" && call["t"] != "toolchain") {
				t.Fatalf("unexpected operation %s", call["t"])
			}
			continue
		}
		var q vmproto.ExecRead
		if json.Unmarshal(call["body"].(json.RawMessage), &q) != nil || q.ID != testSafeVMJobID || q.Max != maxRead || q.WaitMs != 10000 {
			t.Fatalf("bad read %v", call)
		}
		offsets = append(offsets, q.Offset)
	}
	return code, out, diag, offsets
}

func TestPCOutputCursorRestart(t *testing.T) {
	stationTestHome(t)
	root := t.TempDir()
	file := filepath.Join(root, "pc", "exec", testSafeVMJobID+".json")
	job := proto.ActiveJob{ID: testSafeVMJobID, Task: toolchainTask, State: "running"}
	disconnected := proto.Msg{T: "disconnect"}
	first := []proto.Msg{toolReply(toolReady), toolStruct(t, job), toolStruct(t, vmproto.ExecOutput{Offset: 0, Next: 3, Data: []byte("A\xe4\xb8")}), disconnected}
	code, out, diag, off := cursorCommand(t, root, first, "toolchain", "list")
	if code == 0 || out != "A" || !strings.Contains(diag, "pc wait "+job.ID) || fmt.Sprint(off) != "[0 3]" {
		t.Fatalf("first read %d %q %q %v", code, out, diag, off)
	}
	verify := func(want string) {
		data, err := os.ReadFile(file)
		if err != nil || string(data) != want {
			t.Fatalf("progress %q %v, want %s", data, err, want)
		}
	}
	verify(`{"offset":1}`)
	second := []proto.Msg{toolStruct(t, vmproto.ExecOutput{Offset: 1, Next: 5, Data: []byte("中\xe6")}), toolStruct(t, vmproto.ExecOutput{Offset: 5, Next: 5}), disconnected}
	code, out, diag, off = cursorCommand(t, root, second, "wait", job.ID)
	if code == 0 || out != "中" || fmt.Sprint(off) != "[1 5 5]" {
		t.Fatalf("second read %d %q %q %v", code, out, diag, off)
	}
	verify(`{"offset":4}`)
	// An independent JSON reader must fetch the whole report without
	// changing the saved position of the human reader.
	whole := []proto.Msg{toolStruct(t, vmproto.ExecOutput{Offset: 0, Next: 7, Data: []byte("A中文"), Done: true, Exit: &vmproto.ExecExit{ID: job.ID}})}
	code, out, diag, off = cursorCommand(t, root, whole, "--json", "wait", job.ID)
	if code != 0 || !strings.Contains(out, "A中文") || fmt.Sprint(off) != "[0]" {
		t.Fatalf("json %d %q %q %v", code, out, diag, off)
	}
	verify(`{"offset":4}`)
	last := []proto.Msg{toolStruct(t, vmproto.ExecOutput{Offset: 4, Next: 7, Data: []byte("文"), Done: true, Exit: &vmproto.ExecExit{ID: job.ID}})}
	code, out, diag, off = cursorCommand(t, root, last, "wait", job.ID)
	if code != 0 || out != "文" || !strings.Contains(diag, "退出码 0") || fmt.Sprint(off) != "[4]" {
		t.Fatalf("last read %d %q %q %v", code, out, diag, off)
	}
	if children, err := os.ReadDir(filepath.Dir(file)); err != nil || len(children) != 0 {
		t.Fatalf("stale cursor %v %v", children, err)
	}
}

func TestPCOutputCursorScopeAndStaleReader(t *testing.T) {
	c := &client{route: defaultGate, outputRoot: t.TempDir()}
	read := func() outputCursor { return loadOutputCursor(c, testSafeVMJobID, false) }
	initial := read()
	initial.finish(3, false)
	initial.finish(11, false)
	stale := read()
	if stale.offset != 3 || stale.initial == nil || runtime.GOOS != "windows" && stale.initial.Mode().Perm() != 0600 {
		t.Fatalf("wrong initial cursor %+v", stale)
	}
	stale.finish(6, false)
	stale.finish(10, false)
	stale.finish(9, true)
	if read().offset != 6 {
		t.Fatal("stale update or removal")
	}
	for i, route := range []string{stationSocketPath(defaultGate, 2), stationSocketPath(defaultGate, 3), "/run/workspace-compute/ws03/gate.sock", "/run/workspace-compute/ws03/gate-2.sock"} {
		c.route = route
		if cur := read(); cur.path == "" || cur.initial != nil {
			t.Fatalf("cursor leaked to %s: %+v", route, cur)
		}
		read().finish(int64(i+1), false)
		if read().offset != int64(i+1) {
			t.Fatal("missing private station record")
		}
	}
	for _, route := range []string{"", "/tmp/gate.sock", "/run/compute/../compute/gate.sock", "/run/workspace-compute/ws00/gate.sock"} {
		c.route = route
		if read().path != "" {
			t.Fatal("uninstalled socket")
		}
	}
	c.route = defaultGate
	if read().offset != 6 || loadOutputCursor(c, testSafeVMJobID, true).path != "" {
		t.Fatal("default cursor changed")
	}
	for _, id := range []string{"", "vm-a", "../" + testSafeVMJobID, "vm-" + strings.Repeat("Z", 26)} {
		if outputCursorPath(c, id) != "" {
			t.Fatalf("accepted id %q", id)
		}
	}
}

func TestPCOutputCursorRejectsInvalidFiles(t *testing.T) {
	c := &client{route: defaultGate, outputRoot: t.TempDir()}
	file := outputCursorPath(c, testSafeVMJobID)
	read := func() outputCursor { return loadOutputCursor(c, testSafeVMJobID, false) }
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"", `{}`, `{"offset":1.5}`, `{"Offset":1}`, `{"offset":"3"}`, `{"offset":-1}`, `{"offset":true}`, `{"offset":null}`, `{"offset":1,"offset":2}`, `{"offset":3,"id":"x"}`, `{"offset":9223372036854775808}`, `{"offset":4}` + strings.Repeat(" ", 128)} {
		if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		cur := read()
		if cur.path != "" || cur.offset != 0 || cur.initial != nil {
			t.Fatalf("accepted %q", raw)
		}
		cur.finish(99, false)
		cur.finish(100, true)
		if got, err := os.ReadFile(file); err != nil || string(got) != raw {
			t.Fatal("replaced invalid cursor")
		}
	}
	if err := os.WriteFile(file, []byte(`{"offset":9223372036854775807}`), 0600); err != nil {
		t.Fatal(err)
	}
	stale := read()
	if stale.offset != 1<<63-1 {
		t.Fatal("max offset")
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(file, 0644); err != nil {
			t.Fatal(err)
		}
		if read().path != "" {
			t.Fatal("accepted shared file")
		}
		if err := os.Chmod(file, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(file, file+".link"); err != nil {
		t.Fatal(err)
	}
	if read().path != "" {
		t.Fatal("accepted hard link")
	}
	stale.finish(stale.offset, true)
	if _, err := os.Lstat(file); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(file+".link", file); err != nil {
			t.Fatal(err)
		}
		if read().path != "" {
			t.Fatal("accepted symlink")
		}
		redirect := t.TempDir()
		if err := os.Symlink(c.outputRoot, filepath.Join(redirect, "link")); err != nil {
			t.Fatal(err)
		}
		c.outputRoot = filepath.Join(redirect, "link")
		if read().path != "" {
			t.Fatal("followed symlink directory")
		}
	}
}

func TestPCOutputCursorInterrupt(t *testing.T) {
	stationTestHome(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := &client{conn: a, route: defaultGate, outputRoot: t.TempDir()}
	job := proto.ActiveJob{ID: testSafeVMJobID, Task: toolchainTask, State: "running"}
	first := toolStruct(t, vmproto.ExecOutput{Offset: 0, Next: 4, Data: []byte("B\xf0\x9f\x92")})
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		q, err := proto.ReadMsg(b)
		if err != nil || q.T != "exec.read" {
			t.Error("initial read")
			return
		}
		first.ID = q.ID
		if err = proto.WriteMsg(b, first); err != nil {
			t.Error(err)
			return
		}
		q, err = proto.ReadMsg(b)
		var body vmproto.ExecRead
		if err != nil || q.T != "exec.read" || q.Decode(&body) != nil || body.Offset != 4 {
			t.Error("second read")
		}
	}()
	code, out, diag := toolConsole(t, func() error { return waitToolchain(ctx, c, job, false, currentPortClock) })
	<-done
	if code != 130 || out != "B" || !strings.Contains(diag, "pc wait "+job.ID) || loadOutputCursor(c, job.ID, false).offset != 1 {
		t.Fatalf("interrupt %d %q %q", code, out, diag)
	}
}
