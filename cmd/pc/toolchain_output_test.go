package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

func toolStruct(t *testing.T, value any) proto.Msg {
	t.Helper()
	m, err := proto.NewMsg("reply", 0, value)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestPCToolchainStationTypes(t *testing.T) {
	stationTestHome(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	// These are the actual station and guest wire types. No guest or
	// toolchain runner is constructed to make the synthetic receipts.
	status := proto.PcStatus{Online: true, Effective: []string{"native"}, VMState: "running", VMToolchainSupported: true}
	job := proto.ActiveJob{ID: testSafeVMJobID, Task: toolchainTask, State: "done"}
	result := vmproto.ExecOutput{
		Offset: 0, Next: 3, Data: []byte("好"), Done: true,
		Exit: &vmproto.ExecExit{
			ID: job.ID, Code: 0, DurationMs: 0,
			TrackedChanges: &vmproto.TrackedChanges{Paths: []string{"abc", "文件"}, Incomplete: true},
		},
	}
	f, code, out, diag := toolCommand(t, []proto.Msg{toolStruct(t, status), toolStruct(t, job), toolStruct(t, result)}, "list")
	assertToolCalls(t, f, "status", "toolchain", "exec.read")
	want := job.ID + "  虚拟机工具链  已完成\n任务 " + job.ID + " 退出码 0，用时 0.00 秒\n" +
		"命令运行期间有变化的同步文件：\n  \"abc\"\n  \"文件\"\n部分同步文件未能核对，变更清单可能不完整\n"
	if code != 0 || out != "好" || diag != want {
		t.Fatalf("station output: %d %q %q", code, out, diag)
	}
	info := station.JobInfo{ID: job.ID, Task: job.Task, State: "failed", Step: "第一步\t", Message: "失败\u202e"}
	result.Exit.Code, result.Exit.Signal, result.Exit.TrackedChanges = -1, "term", nil
	_, code, out, diag = toolCommand(t, []proto.Msg{toolStruct(t, status), toolStruct(t, info), toolStruct(t, result)}, "list")
	want = job.ID + "  虚拟机工具链  失败  第一步?  失败?\n任务 " + job.ID + " 退出码 -1，用时 0.00 秒\n"
	if code != 1 || out != "好" || diag != want {
		t.Fatalf("extended job output: %d %q %q", code, out, diag)
	}
	if entries, err := os.ReadDir(os.Getenv("XDG_CACHE_HOME")); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected cache entries: %v %v", entries, err)
	}
}

func TestPCToolchainOutputFrames(t *testing.T) {
	stationTestHome(t)
	frames := []vmproto.ExecOutput{
		{Offset: 0, Next: 1, Data: []byte{0xe4}},
		{Offset: 1, Next: 1},
		{Offset: 1, Next: 4, Data: []byte{0xb8, 0xad, 0xe6}},
		{Offset: 9, Next: 17, Data: []byte("字\t\n")},
		{Offset: 17, Next: 27, Data: []byte{0x1b, 0x7f, 0xc2, 0x80, 0xe2, 0x80, 0xae, 0xe2, 0x82, 'A'}},
		{Offset: 27, Next: 29, Data: []byte{0xe2, 0x82}, Done: true, Exit: &vmproto.ExecExit{ID: "vm-job", Code: 0, DurationMs: 1250}},
	}
	replies := []proto.Msg{toolReply(toolReady), toolReply(toolJob)}
	for _, frame := range frames {
		replies = append(replies, toolStruct(t, frame))
	}
	f, code, out, diag := toolCommand(t, replies, "list")
	if code != 0 || out != "中字    \n????�A�" || diag != toolJobLine+"较早的 5 字节输出已轮换\n"+toolExitLine {
		t.Fatalf("decoded: %d %q %q", code, out, diag)
	}
	for i, want := range []int64{0, 1, 1, 4, 17, 27} {
		var got vmproto.ExecRead
		call := f.calls[i+2]
		if call["t"] != "exec.read" || json.Unmarshal(call["body"].(json.RawMessage), &got) != nil ||
			got != (vmproto.ExecRead{ID: "vm-job", Offset: want, Max: maxRead, WaitMs: 10000}) {
			t.Fatalf("request %d: %+v", i, got)
		}
	}
}

func TestPCToolchainMalformedOutput(t *testing.T) {
	for _, raw := range []string{
		`{}`, `{"offset":0}`, `{"next":0}`, `{"offset":null,"next":0}`, `{"offset":0,"next":null}`,
		`{"offset":false,"next":0}`, `{"offset":0,"next":1.5}`, `{"offset":0,"next":9223372036854775808}`,
		`{"offset":0,"next":262145}`, `{"offset":-1,"next":0}`, `{"offset":1,"next":0}`,
		`{"offset":0,"next":0,"done":null}`, `{"offset":0,"next":0,"done":0}`,
		`{"offset":0,"next":0,"data":null}`, `{"offset":0,"next":1,"data":[10]}`,
		`{"offset":0,"next":0,"next":1}`, `{"offset":0,"next":0,"Done":true}`,
	} {
		if _, err := decodeToolchainFrame([]byte(raw), 0); err == nil || err.Error() != "算力站回复的命令输出范围不对" {
			t.Fatalf("range %q: %v", raw, err)
		}
	}
	if _, err := decodeToolchainFrame([]byte(toolDone), 1); err == nil {
		t.Fatal("offset rollback accepted")
	}
	for _, tc := range []struct{ payload, msg string }{
		{`*`, "编码不对"}, {`YXo=\n`, "编码不对"}, {`YQ`, "编码不对"}, {`YWI=`, "长度不对"},
	} {
		raw := fmt.Sprintf(`{"offset":0,"next":1,"data":"%s"}`, tc.payload)
		if _, err := decodeToolchainFrame([]byte(raw), 0); err == nil || !strings.Contains(err.Error(), tc.msg) {
			t.Fatalf("data %s: %v", raw, err)
		}
	}
}

func TestPCToolchainMalformedExit(t *testing.T) {
	job := proto.ActiveJob{ID: "vm-job", Task: toolchainTask, State: "running"}
	for _, raw := range []string{
		"", `null`, `{}`, `{"id":"vm-job","durationMs":1}`, `{"id":"vm-job","code":0}`,
		`{"id":"vm-job","code":null,"durationMs":0}`, `{"id":"vm-job","code":0,"durationMs":null}`,
		`{"id":"vm-wrong","code":0,"durationMs":0}`, `{"id":"vm-job","code":0,"durationMs":-1}`,
		`{"id":"vm-job","code":-2,"durationMs":0}`, `{"id":"vm-job","code":256,"durationMs":0}`,
		`{"id":"vm-job","code":0.0,"durationMs":0}`, `{"id":"vm-job","code":true,"durationMs":0}`,
		`{"id":"vm-job","code":0,"durationMs":0,"timedOut":null}`,
		`{"id":"vm-job","code":0,"durationMs":0,"cancelled":1}`,
		`{"id":"vm-job","code":0,"durationMs":0,"Code":1}`,
		`{"id":"vm-job","code":1,"durationMs":0,"code":0}`,
	} {
		if _, _, err := decodeToolchainExit(job, []byte(raw)); err != errToolchainExit {
			t.Fatalf("terminal reply %q: %v", raw, err)
		}
	}
	stationTestHome(t)
	for _, raw := range []string{
		`{"offset":0,"next":1,"data":"YQ==","done":true}`,
		`{"offset":0,"next":1,"data":"YQ==","exit":` + toolExit + `}`,
	} {
		f, code, out, diag := toolCommand(t, []proto.Msg{toolReply(toolReady), toolReply(toolJob), toolReply(raw)}, "list")
		assertToolCalls(t, f, "status", "toolchain", "exec.read")
		if code != 1 || out != "a" || diag != toolJobLine+toolResume+errToolchainExit.Error()+"\n" {
			t.Fatalf("malformed terminal output: %d %q %q", code, out, diag)
		}
	}
}

func TestPCToolchainExitAndJSON(t *testing.T) {
	stationTestHome(t)
	for _, tc := range []struct {
		exit            int
		timeout, cancel bool
		reason, state   string
		code            int
	}{
		{0, false, false, "", "done", 0},
		{-1, false, false, "", "failed", 1},
		{255, false, false, "", "failed", 1},
		{0, true, false, "（超时）", "failed", 1},
		{0, false, true, "（已取消）", "cancelled", 1},
		{1, true, true, "（超时）", "failed", 1},
	} {
		exit := vmproto.ExecExit{ID: "vm-job", Code: tc.exit, DurationMs: 1249, TimedOut: tc.timeout, Cancelled: tc.cancel}
		last := toolStruct(t, vmproto.ExecOutput{Data: []byte("ok\n"), Next: 3, Done: true, Exit: &exit})
		replies := []proto.Msg{toolReply(toolReady), toolReply(toolJob), last}
		_, code, out, diag := toolCommand(t, replies, "list")
		if code != tc.code || out != "ok\n" || diag != toolJobLine+fmt.Sprintf("任务 vm-job 退出码 %d%s，用时 1.25 秒\n", tc.exit, tc.reason) {
			t.Fatalf("terminal %+v: %d %q %q", tc, code, out, diag)
		}
		_, code, out, diag = toolCommand(t, replies, "--json", "list")
		want := toolchainReport{ID: "vm-job", Task: toolchainTask, State: tc.state, Code: tc.exit, DurationMs: 1249, TimedOut: tc.timeout, Cancelled: tc.cancel, Stdout: "ok\n"}
		var got toolchainReport
		if fields, ok := exactPCFields([]byte(out), "id", "task", "state", "code", "durationMs", "timedOut", "cancelled", "stdout"); !ok || len(fields) != 8 ||
			json.Unmarshal([]byte(out), &got) != nil || got != want || code != tc.code || diag != "" {
			t.Fatalf("JSON %+v: %d %q %q", tc, code, out, diag)
		}
	}
}

func TestPCToolchainChangeAnnotations(t *testing.T) {
	for _, raw := range []string{
		`{"paths":null}`, `{"paths":["z","a"]}`, `{"paths":["a","a"]}`, `{"paths":[".ssh/q"]}`,
		`{"paths":["../escape"]}`, `{"paths":["ok"],"incomplete":null}`, `{"paths":["ok"],"incomplete":1}`,
	} {
		got := toolchainChanges([]byte(raw))
		if !slices.Equal(got, []string{"未能核对项目变更清单"}) {
			t.Fatalf("invalid report %s: %q", raw, got)
		}
	}
	for _, tc := range []struct{ count, width int }{{129, 5}, {126, 200}} {
		paths := make([]string, tc.count)
		for i := range paths {
			paths[i] = fmt.Sprintf("%03d", i) + strings.Repeat("a", tc.width)
		}
		raw, _ := json.Marshal(vmproto.TrackedChanges{Paths: paths})
		if !slices.Equal(toolchainChanges(raw), []string{"未能核对项目变更清单"}) {
			t.Fatalf("oversized report accepted: %+v", tc)
		}
	}
	got := toolchainChanges([]byte(`{"paths":["a<b&中","b\n\u007f\u202e","c\\u2028"]}`))
	want := []string{"命令运行期间有变化的同步文件：", `  "a<b&中"`, `  "b\n\u007f\u202e"`, `  "c\\u2028"`}
	if !slices.Equal(got, want) {
		t.Fatalf("escaped report: %q, want %q", got, want)
	}
	stationTestHome(t)
	terminal := strings.Replace(toolDone, `"durationMs":1250`, `"durationMs":1250,"trackedChanges":{"paths":["../bad"]}`, 1)
	_, code, out, diag := toolCommand(t, []proto.Msg{toolReply(toolReady), toolReply(toolJob), toolReply(terminal)}, "list")
	if code != 0 || out != "" || diag != toolJobLine+toolExitLine+"未能核对项目变更清单\n" {
		t.Fatalf("malformed annotation changed exit: %d %q %q", code, out, diag)
	}
}

func TestPCToolchainLongPollAndDeadline(t *testing.T) {
	stationTestHome(t)
	replies := []proto.Msg{toolReply(toolReady), toolReply(toolJob)}
	for range maxToolReadSegments + 1 {
		replies = append(replies, toolReply(`{"offset":0,"next":0}`))
	}
	replies = append(replies, toolReply(toolDone))
	_, code, out, diag := toolCommand(t, replies, "list")
	if code != 0 || out != "" || diag != toolJobLine+toolExitLine {
		t.Fatalf("long polls: %d %q %q", code, out, diag)
	}
	previous := currentPortClock
	t.Cleanup(func() { currentPortClock = previous })
	now := time.Unix(0, 0)
	currentPortClock.now = func() time.Time {
		defer func() { now = now.Add(fixedJobWaitLimit / 2) }()
		return now
	}
	f, code, out, diag := toolCommand(t, []proto.Msg{toolReply(toolReady), toolReply(toolJob), toolReply(`{"offset":0,"next":0}`)}, "list")
	assertToolCalls(t, f, "status", "toolchain", "exec.read")
	if code != 1 || out != "" || diag != toolJobLine+toolResume+"工具链输出超时\n" {
		t.Fatalf("deadline: %d %q %q", code, out, diag)
	}
}

func TestPCToolchainInterruptStopsReadOnly(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	_ = b.SetDeadline(time.Now().Add(3 * time.Second))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	peer := make(chan error, 1)
	go func() {
		defer b.Close()
		m, err := proto.ReadMsg(b)
		if err != nil || m.T != "exec.read" {
			peer <- fmt.Errorf("first poll %q %v", m.T, err)
			return
		}
		cancel()
		m, err = proto.ReadMsg(b)
		if err != io.EOF && err != io.ErrClosedPipe {
			peer <- fmt.Errorf("unexpected post-interrupt request %q %v", m.T, err)
			return
		}
		peer <- nil
	}()
	code, out, diag := toolConsole(t, func() error {
		job := proto.ActiveJob{ID: "vm-job", State: "running", Task: toolchainTask}
		return waitToolchain(ctx, &client{conn: a}, job, false, currentPortClock)
	})
	if err := <-peer; err != nil || code != 130 || out != "" || diag != toolResume {
		t.Fatalf("interrupt: peer=%v code=%d out=%q diag=%q", err, code, out, diag)
	}
}
