package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

func TestClientCallRejectsMismatchedReplyID(t *testing.T) {
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		r, _ := proto.NewMsg("reply", m.ID+1, proto.PcStatus{Online: true})
		return r
	})
	defer c.close()
	var out proto.PcStatus
	if err := c.call("status", struct{}{}, &out); err == nil || err.Error() != "算力站回复编号不一致" {
		t.Fatalf("mismatched reply accepted: %v", err)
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
	result, err := readTool(c, proto.ActiveJob{ID: "vm-job", Task: "虚拟机工具链", State: "done"})
	if err != nil || result.Stdout != "hello" || result.Code != 0 || result.State != "done" || result.DurationMs != 1 || calls != 1 {
		t.Fatal(result, err, calls)
	}
}

func TestReadToolAllowsMoreThanFortySegments(t *testing.T) {
	a, b := net.Pipe()
	go func() {
		defer b.Close()
		for i := int64(0); i < 41; i++ {
			m, err := proto.ReadMsg(b)
			if err != nil {
				return
			}
			body := vmproto.ExecOutput{Offset: i, Next: i + 1, Data: []byte{'x'}}
			if i == 40 {
				body.Done = true
				body.Exit = &vmproto.ExecExit{ID: "vm-job", Code: 0}
			}
			r, _ := proto.NewMsg("reply", m.ID, body)
			if proto.WriteMsg(b, r) != nil {
				return
			}
		}
	}()
	c := &client{conn: a}
	defer c.close()
	result, err := readTool(c, proto.ActiveJob{ID: "vm-job"})
	if err != nil || result.Stdout != strings.Repeat("x", 41) || result.Code != 0 || result.State != "done" {
		t.Fatal(result, err)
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
	if _, err := readTool(c, proto.ActiveJob{ID: "vm-job"}); err == nil {
		t.Fatal("accepted a shifted tool output")
	}
}

func TestReadToolRejectsWrongExitID(t *testing.T) {
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		body := vmproto.ExecOutput{Done: true, Exit: &vmproto.ExecExit{ID: "other-job", Code: 0}}
		r, _ := proto.NewMsg("reply", m.ID, body)
		return r
	})
	defer c.close()
	if _, err := readTool(c, proto.ActiveJob{ID: "vm-job"}); err == nil {
		t.Fatal("accepted an exit receipt for a different job")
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

func TestJSONFlagCanPrecedeOneShotStationSelector(t *testing.T) {
	t.Setenv("PC_SOCKET", "")
	t.Setenv("COMPUTE_GATE_SOCKET", "")
	t.Setenv("PC_STATION", "")
	old := oneShotStation.Swap(0)
	t.Cleanup(func() { oneShotStation.Store(old) })
	args, slot, err := parseStationSelector([]string{"--站", "2", "status"})
	if err != nil || slot != 2 || !reflect.DeepEqual(args, []string{"status"}) {
		t.Fatalf("selector = %#v, %d, %v", args, slot, err)
	}
	if got := stationSocketPath("/run/compute/gate.sock", slot); got != "/run/compute/gate-2.sock" {
		t.Fatalf("socket = %q", got)
	}
	// The full run path now strips --json before parsing the station selector.
	// Exercise the same ordering without dialing a socket by using tasks.
	if err := run([]string{"--json", "--站", "2", "tasks"}); err != nil {
		t.Fatal(err)
	}
}

func TestOneShotStationSelectorDoesNotPersist(t *testing.T) {
	t.Setenv("PC_SOCKET", "")
	t.Setenv("COMPUTE_GATE_SOCKET", "")
	t.Setenv("PC_STATION", "")
	d := t.TempDir()
	t.Setenv("XDG_STATE_HOME", d)
	if err := run([]string{"--站", "2", "tasks"}); err != nil {
		t.Fatal(err)
	}
	if got := selectedStation(); got != 1 {
		t.Fatalf("one-shot selector changed persistent station to %d", got)
	}
	if got := socketPath(); got != "/run/compute/gate.sock" {
		t.Fatalf("one-shot selector leaked into next command: %q", got)
	}
}

func TestPCStationEnvironmentSelector(t *testing.T) {
	t.Setenv("PC_SOCKET", "")
	t.Setenv("COMPUTE_GATE_SOCKET", "")
	t.Setenv("PC_STATION", "3")
	args, slot, err := parseStationSelector([]string{"status"})
	if err != nil || slot != 3 || !reflect.DeepEqual(args, []string{"status"}) {
		t.Fatalf("selector = %#v, %d, %v", args, slot, err)
	}
	old := oneShotStation.Swap(int32(slot))
	t.Cleanup(func() { oneShotStation.Store(old) })
	if got := socketPath(); got != "/run/compute/gate-3.sock" {
		t.Fatalf("PC_STATION socket = %q", got)
	}
}

func TestStationSelectorValidation(t *testing.T) {
	t.Setenv("PC_STATION", "9")
	if _, _, err := parseStationSelector([]string{"status"}); err == nil {
		t.Fatal("accepted invalid PC_STATION")
	}
	if _, _, err := parseStationSelector([]string{"--站", "2"}); err == nil {
		t.Fatal("accepted missing one-shot command")
	}
	if _, _, err := parseStationSelector([]string{"--站", "9", "status"}); err == nil {
		t.Fatal("accepted invalid one-shot station")
	}
}

func TestPCExitCode(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		want int
	}{
		{name: "success", want: 0},
		{name: "usage", err: errors.New("用法：pc status"), want: 2},
		{name: "station environment", err: errors.New("环境变量 PC_STATION 只能是 1、2、3"), want: 2},
		{name: "number", err: errors.New("strconv.Atoi: parsing \"x\": invalid syntax"), want: 2},
		{name: "offline", err: errors.New("本地算力站不在线（连接拒绝）"), want: 3},
		{name: "failure", err: errors.New("算力站回复格式无效"), want: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := pcExitCode(test.err); got != test.want {
				t.Fatalf("pcExitCode(%v) = %d, want %d", test.err, got, test.want)
			}
		})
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
	if err != nil || string(b) != "????-??-?? ??:??         3 B  a.txt\n????-??-?? ??:??           -  成果/\n" {
		t.Fatal(string(b), err)
	}
	_ = r.Close()
	if err := printFolderUsage(station.DuReply{Path: "成果", Files: 2, Dirs: 1, Bytes: 7}, true); err != nil {
		t.Fatal(err)
	}
}

func TestTransferHelpers(t *testing.T) {
	got, err := parseTransferOptions([]string{"--force", "source.bin", "素材/source.bin"})
	if err != nil || !got.force || !reflect.DeepEqual(got.args, []string{"source.bin", "素材/source.bin"}) {
		t.Fatalf("options %#v %v", got, err)
	}
	if _, err := parseTransferOptions([]string{"--unknown"}); err == nil {
		t.Fatal("accepted unknown transfer flag")
	}
	missing, err := missingBlocks(int64(3*station.ChunkSize+1), [][2]int{{0, 0}, {2, 2}})
	if err != nil || !reflect.DeepEqual(missing, []int{1, 3}) {
		t.Fatalf("missing %#v %v", missing, err)
	}
	if _, err := missingBlocks(int64(station.ChunkSize), [][2]int{{1, 1}}); err == nil {
		t.Fatal("accepted out of range block")
	}
}

func TestRunPutInline(t *testing.T) {
	d := t.TempDir()
	local := filepath.Join(d, "source.txt")
	body := []byte("inline upload")
	if err := os.WriteFile(local, body, 0600); err != nil {
		t.Fatal(err)
	}
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "put" {
			t.Errorf("request %#v", m)
		}
		var q proto.PutReq
		if m.Decode(&q) != nil || q.Path != "素材/source.txt" || q.Size != int64(len(body)) || !reflect.DeepEqual(q.Data, body) || q.Sha256 != digestBytes(body) {
			t.Errorf("put %#v", q)
		}
		r, _ := proto.NewMsg("reply", m.ID, proto.PutReply{Done: true})
		return r
	})
	defer c.close()
	if err := runPut(c, []string{local, "素材/source.txt"}, true); err != nil {
		t.Fatal(err)
	}
}

func TestRunGetInline(t *testing.T) {
	d := t.TempDir()
	target := filepath.Join(d, "download.txt")
	body := []byte("inline download")
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "get" {
			t.Errorf("request %#v", m)
		}
		var q proto.GetReq
		if m.Decode(&q) != nil || q.Path != "成果/result.txt" || q.Max != station.ConfirmFileBytes || q.Free < 1 {
			t.Errorf("get %#v", q)
		}
		r, _ := proto.NewMsg("reply", m.ID, proto.GetReply{Size: int64(len(body)), Sha256: digestBytes(body), Data: body})
		return r
	})
	defer c.close()
	if err := runGet(c, []string{"成果/result.txt", target}, false); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(target)
	if err != nil || !reflect.DeepEqual(got, body) {
		t.Fatalf("download %#v %v", got, err)
	}
}

func TestDecodeChunkDataRaw(t *testing.T) {
	body := []byte("chunk body")
	h := sha256.Sum256(body)
	left, right := net.Pipe()
	defer left.Close()
	go func() { _, _ = right.Write(body); _ = right.Close() }()
	got, err := decodeChunkData(left, proto.ChunkHdr{I: 0, Sha256: hex.EncodeToString(h[:])}, len(body))
	if err != nil || !reflect.DeepEqual(got, body) {
		t.Fatalf("chunk %#v %v", got, err)
	}
}

func TestSendUploadChunkWire(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "chunk.bin")
	body := []byte("upload chunk")
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	left, right := net.Pipe()
	defer left.Close()
	go func() {
		defer right.Close()
		m, err := proto.ReadMsg(right)
		if err != nil || m.T != "chunk" || m.ID != 0 {
			t.Errorf("header %#v %v", m, err)
			return
		}
		var h proto.ChunkHdr
		if station.DecodeStrict(m.Body, &h) != nil || h.I != 0 || h.Sha256 != digestBytes(body) {
			t.Errorf("chunk header %#v", h)
			return
		}
		got := make([]byte, len(body))
		if _, err := io.ReadFull(right, got); err != nil || !reflect.DeepEqual(got, body) {
			t.Errorf("payload %#v %v", got, err)
			return
		}
		ack, _ := proto.NewMsg("ok", 0, map[string]int{"i": 0})
		_ = proto.WriteMsg(right, ack)
	}()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := sendUploadChunk(left, f, int64(len(body)), 0); err != nil {
		t.Fatal(err)
	}
}

func TestUploadLargeSameIsIdempotent(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "large.bin")
	body := bytes.Repeat([]byte("x"), station.InlineBytes+1)
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		var q proto.PutReq
		if m.T != "put" || m.Decode(&q) != nil || q.Size != int64(len(body)) || q.Path != "素材/large.bin" {
			t.Errorf("request %#v", m)
		}
		r, _ := proto.NewMsg("reply", m.ID, proto.PutReply{Same: true})
		return r
	})
	defer c.close()
	if err := uploadLarge(c, "素材/large.bin", path, int64(len(body)), digestBytes(body), false); err != nil {
		t.Fatal(err)
	}
}

func TestDigestFileRejectsSizeDrift(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "drift.bin")
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := digestFile(path, 2); err == nil {
		t.Fatal("accepted a file whose size differs from the request")
	}
}

func TestSendUploadChunkRejectsShortFile(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "short.bin")
	if err := os.WriteFile(path, []byte("short"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	if err := sendUploadChunk(left, f, int64(station.InlineBytes+1), 0); err == nil {
		t.Fatal("accepted a short local file")
	}
}

func TestParallelBlocksUsesDistinctLanes(t *testing.T) {
	blocks := []int{0, 1, 2, 3, 4, 5}
	ready := make(chan struct{}, 3)
	release := make(chan struct{})
	var active, peak atomic.Int32
	var mu sync.Mutex
	seen := make(map[int]int)
	done := make(chan error, 1)
	go func() {
		done <- parallelBlocks(3, blocks, nil, func(lane, block int) error {
			current := active.Add(1)
			for {
				old := peak.Load()
				if current <= old || peak.CompareAndSwap(old, current) {
					break
				}
			}
			mu.Lock()
			seen[block]++
			mu.Unlock()
			ready <- struct{}{}
			<-release
			active.Add(-1)
			if lane < 0 || lane >= 3 {
				return errors.New("invalid lane")
			}
			return nil
		})
	}()
	for range 3 {
		<-ready
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if peak.Load() != 3 {
		t.Fatalf("peak workers = %d, want 3", peak.Load())
	}
	for _, block := range blocks {
		if seen[block] != 1 {
			t.Fatalf("block %d seen %d times", block, seen[block])
		}
	}
}

func TestParallelBlocksClosesOnFailure(t *testing.T) {
	want := errors.New("lane failed")
	var stopped atomic.Int32
	err := parallelBlocks(3, []int{0, 1, 2, 3}, func() { stopped.Add(1) }, func(_ int, block int) error {
		if block == 0 {
			return want
		}
		time.Sleep(10 * time.Millisecond)
		return nil
	})
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
	if stopped.Load() != 1 {
		t.Fatalf("stop callback called %d times", stopped.Load())
	}
}

func digestBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestParseGlobalJSONPreservesExplicitCommandPayload(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
		json bool
	}{
		{"before station", []string{"--json", "--站", "2", "tasks"}, []string{"--站", "2", "tasks"}, true},
		{"after station", []string{"--站", "2", "--json", "status"}, []string{"--站", "2", "status"}, true},
		{"after command", []string{"status", "--json"}, []string{"status"}, true},
		{"literal command arg", []string{"exec", "--", "echo", "--json"}, []string{"exec", "--", "echo", "--json"}, false},
		{"global plus literal command arg", []string{"--json", "exec", "--", "echo", "--json"}, []string{"exec", "--", "echo", "--json"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, jsonOut := parseGlobalJSON(tc.in)
			if jsonOut != tc.json || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got=%#v json=%v, want=%#v json=%v", got, jsonOut, tc.want, tc.json)
			}
		})
	}
}
