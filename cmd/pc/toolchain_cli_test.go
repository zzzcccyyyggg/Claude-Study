package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/vmproto"
)

const (
	toolReady    = `{"online":true,"effective":["native"],"vm_toolchain_supported":true,"vm_state":"running","stream_supported":true,"stream_connected":true}`
	toolJob      = `{"id":"vm-job","task":"虚拟机工具链","state":"queued"}`
	toolExit     = `{"id":"vm-job","code":0,"durationMs":1250}`
	toolDone     = `{"offset":0,"next":0,"done":true,"exit":` + toolExit + `}`
	toolBusy     = `{"code":"busy","msg":"每秒请求过多，请稍后再试"}`
	toolJobLine  = "vm-job  虚拟机工具链  排队中\n"
	toolResume   = "可用 pc jobs 查看，pc wait vm-job 接着取输出\n"
	toolExitLine = "任务 vm-job 退出码 0，用时 1.25 秒\n"
)

func toolReply(body string) proto.Msg { return pcReply("reply", body) }

// Drain both pipes concurrently so even a full output page cannot block
// the client. All station requests go to pcFixture over net.Pipe.
func toolConsole(t *testing.T, run func() error) (int, string, string) {
	t.Helper()
	capture := func(dst **os.File) func() string {
		old := *dst
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		*dst = w
		t.Cleanup(func() { *dst = old; _ = w.Close(); _ = r.Close() })
		ch := make(chan string, 1)
		go func() {
			defer r.Close()
			b, err := io.ReadAll(r)
			if err != nil {
				t.Errorf("console read: %v", err)
			}
			ch <- string(b)
		}()
		return func() string {
			*dst = old
			_ = w.Close()
			return <-ch
		}
	}
	stdout, stderr := capture(&os.Stdout), capture(&os.Stderr)
	code := reportPCResult(run())
	return code, stdout(), stderr()
}

func toolCommand(t *testing.T, replies []proto.Msg, args ...string) (*pcFixture, int, string, string) {
	t.Helper()
	f := &pcFixture{t: t, replies: replies}
	code, stdout, stderr := toolConsole(t, func() error {
		return f.command(syntheticMulti, append([]string{"--站", "2", "toolchain"}, args...)...)
	})
	return f, code, stdout, stderr
}

func assertToolCalls(t *testing.T, f *pcFixture, ops ...string) {
	t.Helper()
	path := stationSocketPath(defaultGate, 2)
	if len(f.paths) != 1 || f.paths[0] != path || len(f.calls) != len(ops) {
		t.Fatalf("station paths=%v requests=%v, want %s %v", f.paths, f.calls, path, ops)
	}
	for i, call := range f.calls {
		body := call["body"].(json.RawMessage)
		if call["path"] != path || call["t"] != ops[i] || (ops[i] == "status" || ops[i] == "vm.ensure") && string(body) != "{}" {
			t.Fatalf("request %d: %v %s, wanted %s on %s", i, call, body, ops[i], path)
		}
	}
}

func TestPCToolchainArguments(t *testing.T) {
	stationTestHome(t)
	pins, err := vmproto.ClientCatalog()
	if err != nil || len(pins) != 13 {
		t.Fatalf("pins %d %v", len(pins), err)
	}
	for _, pin := range pins {
		q, err := toolRequest([]string{"add", pin.ID})
		if err != nil || q.Op != "add" || q.Tool != pin.ID || q.SHA256 != pin.SHA256 || len(q.Packages) != 0 {
			t.Fatalf("wrong pin %q: %+v %v", pin.ID, q, err)
		}
	}
	maxArgs := []string{"apt"}
	for i := range 32 {
		maxArgs = append(maxArgs, fmt.Sprintf("p%d", i))
	}
	maxArgs[1] = strings.Repeat("a", 128)
	q, err := toolRequest(maxArgs)
	if err != nil || !slices.Equal(q.Packages, maxArgs[1:]) {
		t.Fatalf("32 packages: %+v %v", q, err)
	}
	const usage = "用法：pc toolchain list | pc toolchain add 工具@版本 | pc toolchain rm 工具@版本 | pc toolchain apt 包名…（1 至 32 个） | pc toolchain apt --组 基础|浏览器\n可选工具：java@17、java@21、node@20、node@22、node@24、python@3.10、python@3.11、python@3.12、python@3.13、go@1.26、go@1.27、maven@3.9、gradle@8"
	for _, args := range [][]string{
		{}, {"list", "extra"}, {"add"}, {"add", "java@8"}, {"add", "go@1.26", "extra"},
		{"rm"}, {"rm", "java@1.2.3.4"}, {"rm", "java@12345"}, {"rm", "Java@8"}, {"rm", "go@３"},
		{"apt"}, {"apt", "-x"}, {"apt", "q"}, {"apt", "jq", "jq"}, {"apt", "Jq"}, {"apt", "包名"},
		{"apt", "--组"}, {"apt", "--组", "浏览"}, {"apt", "--组", "基础", "jq"}, {"apt", "jq", "--组"},
		{"apt", strings.Repeat("x", 129)}, append(maxArgs, "p32"), {"owner-apt-remove", "jq"}, {"--", "list"},
	} {
		f := &pcFixture{t: t}
		err := f.command(syntheticMulti, append([]string{"toolchain"}, args...)...)
		if pcExitCode(err) != 2 || err.Error() != usage || len(f.paths) != 0 {
			t.Fatalf("%v: %v, dialled %v", args, err, f.paths)
		}
	}
}

func TestPCToolchainRequestBodies(t *testing.T) {
	stationTestHome(t)
	for _, tc := range []struct{ args, body string }{
		{"list", `{"op":"list"}`},
		{"rm python@3.9.10", `{"op":"rm","tool":"python@3.9.10"}`},
		{"apt --组 浏览器", `{"op":"apt","packages":["chromium"]}`},
		{"apt --组 基础", `{"op":"apt","packages":["jq","rsync","bc","wget","zstd","sqlite3","openssh-client","cmake","netcat-openbsd","strace","lsof","htop"]}`},
		{"apt zstd g++ liba.b 7zip bc", `{"op":"apt","packages":["zstd","g++","liba.b","7zip","bc"]}`},
		{"add node@24", `{"op":"add","tool":"node@24","sha256":"48cc0e21e048790e54c0cf5749c2725005313d652651c40b7a21feb9697aaf75"}`},
	} {
		f, code, out, diag := toolCommand(t, []proto.Msg{toolReply(toolReady), toolReply(toolJob), toolReply(toolDone)}, strings.Fields(tc.args)...)
		assertToolCalls(t, f, "status", "toolchain", "exec.read")
		got := string(f.calls[1]["body"].(json.RawMessage))
		read := string(f.calls[2]["body"].(json.RawMessage))
		if code != 0 || out != "" || diag != toolJobLine+toolExitLine || got != tc.body ||
			read != `{"id":"vm-job","offset":0,"max":262144,"waitMs":10000}` {
			t.Fatalf("%s: code=%d out=%q err=%q submit=%s read=%s", tc.args, code, out, diag, got, read)
		}
	}
}

func TestPCToolchainAdmission(t *testing.T) {
	stationTestHome(t)
	for _, tc := range []struct {
		raw  string
		code int
		msg  string
	}{
		{`null`, 1, "本地算力站回复不对"},
		{`{"online":false}`, 3, "不在线"},
		{`{"online":true,"paused":true}`, 1, "本地算力站已暂停"},
		{`{"online":true,"effective":[],"server":["native"],"set":["native"]}`, 1, "电脑上没同意"},
		{`{"online":true,"effective":["native"]}`, 1, "版本过旧"},
		{strings.Replace(toolReady, `"vm_toolchain_supported":true`, `"vm_toolchain_supported":null`, 1), 1, "状态回复无效"},
		{strings.Replace(toolReady, `"vm_toolchain_supported"`, `"VM_TOOLCHAIN_SUPPORTED"`, 1), 1, "状态回复无效"},
		{strings.Replace(toolReady, `"vm_toolchain_supported":true`, `"vm_toolchain_supported":false,"vm_toolchain_supported":true`, 1), 1, "状态回复无效"},
		{strings.Replace(toolReady, "running", "stopping", 1), 1, "正在关机"},
		{strings.Replace(toolReady, "running", "error", 1), 1, "尚未就绪"},
		{strings.Replace(toolReady, `"stream_supported":true`, `"stream_supported":false`, 1), 1, "不支持虚拟机流连接"},
	} {
		f, code, out, diag := toolCommand(t, []proto.Msg{toolReply(tc.raw)}, "apt", "jq")
		assertToolCalls(t, f, "status")
		if code != tc.code || out != "" || !strings.Contains(diag, tc.msg) {
			t.Fatalf("%s: code=%d out=%q diag=%q", tc.raw, code, out, diag)
		}
	}
	for _, tc := range []struct {
		catalog string
		code    int
	}{
		{`{"mode":"multi","max":3,"stations":[{"slot":1},{"slot":3}]}`, 1},
		{`{"mode":"multi","max":3,"stations":[{"slot":1},{"slot":2,"expired":true,"expires":"2024-01-01T00:00:00Z"}]}`, 3},
	} {
		f := &pcFixture{t: t}
		err := f.command(tc.catalog, "--站", "2", "toolchain", "list")
		if pcExitCode(err) != tc.code || len(f.paths) != 0 {
			t.Fatalf("unexpected station admission: %v paths %v", err, f.paths)
		}
	}
}

func TestPCToolchainBootAndStream(t *testing.T) {
	stationTestHome(t)
	elapsed := testPortClock(t)
	ready, ack := toolReply(toolReady), toolReply("{}")
	off := toolReply(strings.Replace(toolReady, "running", "off", 1))
	starting := toolReply(strings.Replace(toolReady, "running", "starting", 1))
	configuring := toolReply(strings.Replace(toolReady, "running", "configuring", 1))
	noLink := toolReply(strings.Replace(toolReady, `"stream_connected":true`, `"stream_connected":false`, 1))
	busy := pcReply("error", toolBusy)
	job, done := toolReply(toolJob), toolReply(toolDone)
	for _, args := range [][]string{{"list"}, {"rm", "java@8"}} {
		before := elapsed()
		offlineStream := toolReply(`{"online":true,"effective":["native"],"vm_toolchain_supported":true,"vm_state":"off"}`)
		f, code, out, diag := toolCommand(t, []proto.Msg{offlineStream, ack, job, done}, args...)
		assertToolCalls(t, f, "status", "vm.ensure", "toolchain", "exec.read")
		if code != 0 || out != "" || diag != toolJobLine+toolExitLine || elapsed() != before {
			t.Fatalf("non-stream %v: %d %q %q", args, code, out, diag)
		}
	}
	f, code, _, diag := toolCommand(t, []proto.Msg{off, busy, ack, starting, configuring, ready, job, busy, busy, done}, "apt", "jq")
	assertToolCalls(t, f, "status", "vm.ensure", "vm.ensure", "status", "status", "status", "toolchain", "exec.read", "exec.read", "exec.read")
	if code != 0 || diag != toolJobLine+toolExitLine || elapsed() != 4*time.Second {
		t.Fatalf("boot and retries: %d %q elapsed %v", code, diag, elapsed())
	}
	for _, tc := range []struct {
		second  proto.Msg
		message string
	}{
		{noLink, "请先运行 pc vm connect"},
		{toolReply(`{"online":true,"paused":true}`), "已暂停"},
		{toolReply(strings.Replace(toolReady, `"vm_toolchain_supported":true`, `"vm_toolchain_supported":false`, 1)), "版本过旧"},
	} {
		f, code, _, diag := toolCommand(t, []proto.Msg{noLink, tc.second}, "add", "go@1.27")
		assertToolCalls(t, f, "status", "status")
		if code != 1 || !strings.Contains(diag, tc.message) {
			t.Fatalf("stream denied: %d %q", code, diag)
		}
	}
	f, code, _, diag = toolCommand(t, []proto.Msg{noLink, ready, job, done}, "add", "go@1.27")
	assertToolCalls(t, f, "status", "status", "toolchain", "exec.read")
	if code != 0 || diag != toolJobLine+toolExitLine {
		t.Fatalf("stream ready: %d %q", code, diag)
	}
	f, code, _, diag = toolCommand(t, []proto.Msg{off, toolReply("null")}, "list")
	assertToolCalls(t, f, "status", "vm.ensure")
	if code != 1 || !strings.Contains(diag, "回复不对") {
		t.Fatalf("boot ack: %d %q", code, diag)
	}
	before := elapsed()
	replies := []proto.Msg{off, ack}
	ops := []string{"status", "vm.ensure"}
	for range 25 {
		replies = append(replies, starting)
		ops = append(ops, "status")
	}
	f, code, _, diag = toolCommand(t, replies, "apt", "jq")
	assertToolCalls(t, f, ops...)
	if code != 1 || !strings.Contains(diag, "尚未就绪") || elapsed()-before != 12*time.Second {
		t.Fatalf("boot deadline: %d %q %v", code, diag, elapsed()-before)
	}
}

func TestPCToolchainNeverResubmit(t *testing.T) {
	stationTestHome(t)
	elapsed := testPortClock(t)
	for _, tc := range []struct {
		reply   proto.Msg
		code    int
		message string
	}{
		{pcReply("error", toolBusy), 1, "每秒请求过多"},
		{pcReply("error", `{"code":"disabled","msg":"站端拒绝\u202e"}`), 1, "站端拒绝?"},
		{proto.Msg{T: "disconnect"}, 3, "pc ls"},
		{toolReply("[]"), 1, "回复不对"},
		{toolReply(`{}`), 1, "任务编号或状态不对"},
		{toolReply(strings.Replace(toolJob, "queued", "unknown", 1)), 1, "任务编号或状态不对"},
		{toolReply(strings.Replace(toolJob, "vm-job", "vm-?", 1)), 1, "任务编号或状态不对"},
		{toolReply(strings.Replace(toolJob, "vm-job", "vm-", 1)), 1, "虚拟机任务不对"},
		{toolReply(strings.Replace(toolJob, "vm-job", "vm-"+strings.Repeat("x", 38), 1)), 1, "虚拟机任务不对"},
		{toolReply(strings.Replace(toolJob, "vm-job", "other-job", 1)), 1, "虚拟机任务不对"},
		{toolReply(strings.Replace(toolJob, "虚拟机工具链", "虚拟机命令", 1)), 1, "虚拟机任务不对"},
		{toolReply(strings.Replace(toolJob, `"id"`, `"id":"vm-old","id"`, 1)), 1, "任务编号或状态不对"},
		{toolReply(strings.Replace(toolJob, `"id"`, `"ID"`, 1)), 1, "任务编号或状态不对"},
	} {
		f, code, out, diag := toolCommand(t, []proto.Msg{toolReply(toolReady), tc.reply}, "list")
		assertToolCalls(t, f, "status", "toolchain")
		if code != tc.code || out != "" || !strings.Contains(diag, tc.message) || strings.Contains(diag, toolResume) || elapsed() != 0 {
			t.Fatalf("unexpected reply: %d %q %q %v", code, out, diag, elapsed())
		}
	}
}

func TestPCToolchainReadRetries(t *testing.T) {
	stationTestHome(t)
	busy := pcReply("error", toolBusy)
	for _, tc := range []struct {
		replies []proto.Msg
		code    int
		delay   time.Duration
		msg     string
	}{
		{[]proto.Msg{busy, busy, busy}, 1, 2 * time.Second, "每秒请求过多"},
		{[]proto.Msg{pcReply("error", `{"code":"busy","msg":"工具链忙"}`)}, 1, 0, "工具链忙"},
		{[]proto.Msg{pcReply("error", `{"code":"disabled","msg":"每秒请求过多，请稍后再试"}`)}, 1, 0, "每秒请求过多"},
		{[]proto.Msg{pcReply("error", `{"code":"busy","msg":"每秒请求过多，请稍后再试","ok":true}`)}, 1, 0, "请求失败"},
		{[]proto.Msg{{T: "disconnect"}}, 3, 0, "断开了"},
	} {
		elapsed := testPortClock(t)
		replies := append([]proto.Msg{toolReply(toolReady), toolReply(toolJob)}, tc.replies...)
		f, code, out, diag := toolCommand(t, replies, "list")
		ops := []string{"status", "toolchain"}
		for range tc.replies {
			ops = append(ops, "exec.read")
		}
		assertToolCalls(t, f, ops...)
		if code != tc.code || out != "" || !strings.HasPrefix(diag, toolJobLine+toolResume) || !strings.Contains(diag, tc.msg) || elapsed() != tc.delay {
			t.Fatalf("read error: %d %q %q %v", code, out, diag, elapsed())
		}
	}
}
