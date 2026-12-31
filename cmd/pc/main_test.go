package main

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

func serveOne(t *testing.T, fn func(proto.Msg) proto.Msg) *client {
	t.Helper()
	a, b := net.Pipe()
	go func() {
		defer b.Close()
		m, err := proto.ReadMsg(b)
		if err != nil {
			return
		}
		_ = proto.WriteMsg(b, fn(m))
	}()
	return &client{conn: a}
}

func TestClientCallStatus(t *testing.T) {
	want := proto.PcStatus{Online: true, Version: "fixture", Effective: []string{"task"}}
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "status" || m.ID != 1 {
			t.Errorf("request %#v", m)
		}
		r, _ := proto.NewMsg("reply", m.ID, want)
		return r
	})
	defer c.close()
	var got proto.PcStatus
	if err := c.call("status", struct{}{}, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v want %#v", got, want)
	}
}

func TestClientCallError(t *testing.T) {
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		r, _ := proto.NewMsg("error", m.ID, proto.ErrorBody{Code: "offline", Msg: "离线"})
		return r
	})
	defer c.close()
	if err := c.call("jobs", struct{}{}, nil); err == nil || err.Error() != "离线" {
		t.Fatal(err)
	}
}

func TestToolRequestGroupsAndPins(t *testing.T) {
	q, err := toolRequest([]string{"apt", "--组", "基础"})
	if err != nil || q.Op != "apt" || len(q.Packages) != 12 || q.Packages[0] != "jq" {
		t.Fatal(q, err)
	}
	q, err = toolRequest([]string{"add", "go@1.26"})
	if err != nil || q.Tool != "go@1.26" || len(q.SHA256) != 64 {
		t.Fatal(q, err)
	}
	if _, err = toolRequest([]string{"apt", "jq", "jq"}); err == nil {
		t.Fatal("duplicate package accepted")
	}
}

func TestReadToolOutput(t *testing.T) {
	calls := 0
	a, b := net.Pipe()
	go func() {
		defer b.Close()
		for {
			m, err := proto.ReadMsg(b)
			if err != nil {
				return
			}
			calls++
			body := vmproto.ExecOutput{Offset: 0, Next: 5, Data: []byte("hello"), Done: true, Exit: &vmproto.ExecExit{ID: "vm-job", Code: 0, DurationMs: 1}}
			r, _ := proto.NewMsg("reply", m.ID, body)
			if proto.WriteMsg(b, r) != nil {
				return
			}
		}
	}()
	c := &client{conn: a}
	defer c.close()
	text, code, err := readTool(c, proto.ActiveJob{ID: "vm-job", Task: "虚拟机工具链", State: "done"})
	if err != nil || text != "hello" || code != 0 || calls != 1 {
		t.Fatal(text, code, err, calls)
	}
}

func TestReadToolRejectsOffsetDrift(t *testing.T) {
	a, b := net.Pipe()
	go func() {
		defer b.Close()
		m, err := proto.ReadMsg(b)
		if err != nil {
			return
		}
		body := vmproto.ExecOutput{Offset: 1, Next: 2, Data: []byte("x"), Done: true,
			Exit: &vmproto.ExecExit{ID: "vm-job", Code: 0}}
		r, _ := proto.NewMsg("reply", m.ID, body)
		_ = proto.WriteMsg(b, r)
	}()
	c := &client{conn: a}
	defer c.close()
	if _, _, err := readTool(c, proto.ActiveJob{ID: "vm-job"}); err == nil {
		t.Fatal("accepted a shifted tool output")
	}
}

func TestRequestVMPower(t *testing.T) {
	for _, op := range []string{"ensure", "stop"} {
		op := op
		c := serveOne(t, func(m proto.Msg) proto.Msg {
			if m.T != "vm."+op || m.ID != 1 {
				t.Errorf("request %#v", m)
			}
			var body map[string]any
			if m.Decode(&body) != nil || len(body) != 0 {
				t.Errorf("body %#v", body)
			}
			r, _ := proto.NewMsg("reply", m.ID, map[string]any{})
			return r
		})
		out, err := requestVMPower(c, op)
		c.close()
		if err != nil || len(out) != 0 {
			t.Fatalf("%s: %#v %v", op, out, err)
		}
	}
	if _, err := requestVMPower(&client{}, "reset"); err == nil {
		t.Fatal("accepted an unknown VM power operation")
	}
}

func TestSelectStationUsesPrivateState(t *testing.T) {
	d := t.TempDir()
	t.Setenv("XDG_STATE_HOME", d)
	if err := selectStation(2); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(d, "pc", "station"))
	if err != nil || string(b) != "2\n" {
		t.Fatal(string(b), err)
	}
	if info, err := os.Stat(filepath.Join(d, "pc")); err != nil || (os.PathSeparator == '/' && info.Mode().Perm() != 0700) {
		t.Fatal(info, err)
	}
}

func TestSocketPathUsesSelectedStation(t *testing.T) {
	d := t.TempDir()
	t.Setenv("XDG_STATE_HOME", d)
	t.Setenv("PC_SOCKET", "")
	t.Setenv("COMPUTE_GATE_SOCKET", "")
	if got := socketPath(); got != "/run/compute/gate.sock" {
		t.Fatalf("default socket = %q", got)
	}
	if err := selectStation(2); err != nil {
		t.Fatal(err)
	}
	if got := socketPath(); got != "/run/compute/gate-2.sock" {
		t.Fatalf("selected socket = %q", got)
	}
	if err := selectStation(3); err != nil {
		t.Fatal(err)
	}
	if got := socketPath(); got != "/run/compute/gate-3.sock" {
		t.Fatalf("selected socket = %q", got)
	}
	if err := os.WriteFile(filepath.Join(d, "pc", "station"), []byte("broken\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := socketPath(); got != "/run/compute/gate.sock" {
		t.Fatalf("invalid state socket = %q", got)
	}
}

func TestSocketPathEnvironmentOverridesSelection(t *testing.T) {
	d := t.TempDir()
	t.Setenv("XDG_STATE_HOME", d)
	if err := selectStation(3); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PC_SOCKET", "/custom/pc.sock")
	t.Setenv("COMPUTE_GATE_SOCKET", "/custom/compute.sock")
	if got := socketPath(); got != "/custom/pc.sock" {
		t.Fatalf("PC_SOCKET = %q", got)
	}
	t.Setenv("PC_SOCKET", "")
	if got := socketPath(); got != "/custom/compute.sock" {
		t.Fatalf("COMPUTE_GATE_SOCKET = %q", got)
	}
}

func TestStationSocketPathLeavesUnknownBase(t *testing.T) {
	for _, base := range []string{"gate.sock", "/run/compute/control.sock", "/run/compute/gate-2.sock"} {
		if got := stationSocketPath(base, 2); got != base {
			t.Fatalf("base %q changed to %q", base, got)
		}
	}
	for _, slot := range []int{0, 4} {
		if got := stationSocketPath("/run/compute/gate.sock", slot); got != "/run/compute/gate.sock" {
			t.Fatalf("slot %d changed base to %q", slot, got)
		}
	}
}

func TestStatusJSONIsStable(t *testing.T) {
	got, err := json.Marshal(proto.PcStatus{Online: true, Effective: []string{"task"}})
	if err != nil || string(got) != `{"online":true,"effective":["task"]}` {
		t.Fatal(string(got), err)
	}
}

func TestFixedTaskCatalogue(t *testing.T) {
	if len(fixedTasks) != 34 || fixedTasks[0] != "自检" || fixedTasks[len(fixedTasks)-1] != "语音转文字" {
		t.Fatalf("unexpected task catalogue %d", len(fixedTasks))
	}
}

func TestFolderCommandHelpers(t *testing.T) {
	list := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "ls" {
			t.Errorf("request %s", m.T)
		}
		var q station.PathReq
		if m.Decode(&q) != nil || q.Path != "素材" {
			t.Errorf("path %#v", q)
		}
		r, _ := proto.NewMsg("reply", m.ID, station.LsReply{Path: q.Path, Dir: true, Entries: []station.Entry{{Name: "a.txt", Size: 3}}})
		return r
	})
	out, err := listFolder(list, "素材")
	list.close()
	if err != nil || len(out.Entries) != 1 || out.Entries[0].Size != 3 {
		t.Fatal(out, err)
	}

	usage := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "du" {
			t.Errorf("request %s", m.T)
		}
		r, _ := proto.NewMsg("reply", m.ID, station.DuReply{Path: "素材", Files: 2, Bytes: 9})
		return r
	})
	summary, err := folderUsage(usage, "素材")
	usage.close()
	if err != nil || summary.Files != 2 || summary.Bytes != 9 {
		t.Fatal(summary, err)
	}

	moved := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "mv" {
			t.Errorf("request %s", m.T)
		}
		var q station.MoveReq
		if m.Decode(&q) != nil || q.From != "素材/a" || q.To != "素材/b" {
			t.Errorf("move %#v", q)
		}
		r, _ := proto.NewMsg("reply", m.ID, map[string]bool{"moved": true})
		return r
	})
	if err := moveFolder(moved, "素材/a", "素材/b"); err != nil {
		t.Fatal(err)
	}
	moved.close()

	removed := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "rm" {
			t.Errorf("request %s", m.T)
		}
		var q station.PathReq
		if m.Decode(&q) != nil || q.Path != "素材/tmp" || !q.Recursive {
			t.Errorf("remove %#v", q)
		}
		r, _ := proto.NewMsg("reply", m.ID, station.RmReply{Removed: 2})
		return r
	})
	result, err := removeFolder(removed, "素材/tmp", true, false)
	removed.close()
	if err != nil || result.Removed != 2 {
		t.Fatal(result, err)
	}
}

func TestFolderCommandPathValidation(t *testing.T) {
	for _, raw := range []string{"/tmp", "../x", "-r"} {
		if _, err := folderPath(raw); err == nil {
			t.Fatal("accepted", raw)
		}
	}
	if _, err := removeFolder(&client{}, ".", false, false); err == nil {
		t.Fatal("accepted root removal")
	}
}

func TestFolderPathGuards(t *testing.T) {
	if got, err := folderPath("成果/报告.txt"); err != nil || got != "成果/报告.txt" {
		t.Fatal(got, err)
	}
	for _, raw := range []string{"../secret", "/tmp/x", "成果/../x"} {
		if _, err := folderPath(raw); err == nil {
			t.Fatal("accepted", raw)
		}
	}
	if _, err := removeFolder(&client{}, ".", false, false); err == nil {
		t.Fatal("root removal accepted")
	}
}

func TestFolderRequestsWire(t *testing.T) {
	t.Run("ls", func(t *testing.T) {
		c := serveOne(t, func(m proto.Msg) proto.Msg {
			if m.T != "ls" {
				t.Errorf("request %#v", m)
			}
			var q station.PathReq
			if m.Decode(&q) != nil || q.Path != "成果" || q.Recursive {
				t.Errorf("body %#v", m.Body)
			}
			r, _ := proto.NewMsg("reply", m.ID, station.LsReply{Path: q.Path, Dir: true, Entries: []station.Entry{{Name: "a.txt", Size: 3}}})
			return r
		})
		defer c.close()
		got, err := listFolder(c, "成果")
		if err != nil || len(got.Entries) != 1 || got.Entries[0].Size != 3 {
			t.Fatal(got, err)
		}
	})
	t.Run("du", func(t *testing.T) {
		c := serveOne(t, func(m proto.Msg) proto.Msg {
			if m.T != "du" {
				t.Errorf("request %#v", m)
			}
			var q station.PathReq
			if m.Decode(&q) != nil || q.Path != "成果" {
				t.Errorf("body %#v", m.Body)
			}
			r, _ := proto.NewMsg("reply", m.ID, station.DuReply{Path: q.Path, Files: 2, Bytes: 7})
			return r
		})
		defer c.close()
		got, err := folderUsage(c, "成果")
		if err != nil || got.Files != 2 || got.Bytes != 7 {
			t.Fatal(got, err)
		}
	})
	t.Run("mv", func(t *testing.T) {
		c := serveOne(t, func(m proto.Msg) proto.Msg {
			if m.T != "mv" {
				t.Errorf("request %#v", m)
			}
			var q station.MoveReq
			if m.Decode(&q) != nil || q.From != "a.txt" || q.To != "b.txt" {
				t.Errorf("body %#v", m.Body)
			}
			r, _ := proto.NewMsg("reply", m.ID, map[string]bool{"moved": true})
			return r
		})
		defer c.close()
		if err := moveFolder(c, "a.txt", "b.txt"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("rm force", func(t *testing.T) {
		c := serveOne(t, func(m proto.Msg) proto.Msg {
			if m.T != "rm" {
				t.Errorf("request %#v", m)
			}
			var q station.PathReq
			if m.Decode(&q) != nil || q.Path != "成果" || !q.Recursive {
				t.Errorf("body %#v", m.Body)
			}
			r, _ := proto.NewMsg("error", m.ID, proto.ErrorBody{Code: "notfound", Msg: "没有这个文件"})
			return r
		})
		defer c.close()
		got, err := removeFolder(c, "成果", true, true)
		if err != nil || got.Removed != 0 {
			t.Fatal(got, err)
		}
	})
}

func TestFolderOutputModes(t *testing.T) {
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	if err = printFolderList(station.LsReply{Entries: []station.Entry{{Name: "a.txt", Size: 3}, {Name: "成果", Dir: true}}}, false); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	os.Stdout = old
	b, err := io.ReadAll(r)
	if err != nil || string(b) != "a.txt\t3\n成果/\n" {
		t.Fatal(string(b), err)
	}
	_ = r.Close()
	if err := printFolderUsage(station.DuReply{Path: "成果", Files: 2, Dirs: 1, Bytes: 7}, true); err != nil {
		t.Fatal(err)
	}
}
