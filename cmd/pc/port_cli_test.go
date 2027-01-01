package main

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
)

// pcFixture labels each net.Pipe with its synthetic slot. Neither endpoint
// opens a network socket. No agent, listener or stream is started.
const portReadyBody = `{"online":true,"effective":["native"],"vm_port_supported":true,"stream_supported":true,"vm_state":"running","stream_connected":true}`

func portFixture(t *testing.T, replies ...proto.Msg) *pcFixture {
	t.Helper()
	return &pcFixture{t: t, replies: replies}
}

func portStatusFrame(state string, connected bool) proto.Msg {
	m, _ := proto.NewMsg("reply", 0, proto.PcStatus{
		Online: true, Effective: []string{"native"}, VMPortSupported: true, StreamSupported: true,
		VMState: state, StreamConnected: connected,
	})
	return m
}

func requirePortCalls(t *testing.T, f *pcFixture, expected ...string) {
	t.Helper()
	var got []string
	for _, call := range f.calls {
		op := call["t"].(string)
		body := call["body"].(json.RawMessage)
		if op == "port" {
			op = string(body)
		} else if string(body) != "{}" {
			t.Fatalf("unexpected %s body %s", op, body)
		}
		got = append(got, op)
	}
	if !slices.Equal(got, expected) {
		t.Fatalf("calls %v, want %v", got, expected)
	}
}

func TestPCPortArgumentsBeforeDial(t *testing.T) {
	stationTestHome(t)
	for _, args := range [][]string{
		{""}, {"0"}, {"00"}, {"0001"}, {"-1"}, {"+1"}, {"１２"}, {"65536"}, {"123456"}, {" 1"}, {"1 "},
		{"list", "80"}, {"open"}, {"close"}, {"--关", "1"}, {"1", "close"}, {"1", "--关", "--关"},
		{"--列出", "80"}, {"--", "80"}, {"other", "80"}, {"open", "01"}, {"close", "65536"},
	} {
		f := portFixture(t)
		err := f.command(syntheticMulti, append([]string{"port"}, args...)...)
		if pcExitCode(err) != 2 || !errors.Is(err, errPortUsage) || len(f.paths) != 0 {
			t.Fatalf("args %q, paths %q, err %v", args, f.paths, err)
		}
	}
}

func TestPCPortSyntaxAndOutput(t *testing.T) {
	stationTestHome(t)
	for _, tc := range []struct {
		args                 []string
		request, ports, want string
	}{
		{nil, `{"op":"list"}`, "[]", "当前没有已登记的虚拟机端口\n"},
		{[]string{"--列出"}, `{"op":"list"}`, "[1,65535]", "127.0.0.1:1\n127.0.0.1:65535\n"},
		{[]string{"list", "--json"}, `{"op":"list"}`, "[]", "{\"ports\":[]}\n"},
		{[]string{"1"}, `{"op":"open","port":1}`, "[1]", "已开启 TCP 转发 127.0.0.1:1。HTTP 服务可在隔离区访问 http://127.0.0.1:1/\n"},
		{[]string{"65535", "--关"}, `{"op":"close","port":65535}`, "[1]", "端口 65535 的转发已关闭\n"},
		{[]string{"open", "65535", "--json"}, `{"op":"open","port":65535}`, "[1,65535]", "{\"ports\":[1,65535]}\n"},
		{[]string{"close", "1", "--json"}, `{"op":"close","port":1}`, "[2,3,4,5,6,7,8,9]", "{\"ports\":[2,3,4,5,6,7,8,9]}\n"},
	} {
		f := portFixture(t, pcReply("reply", portReadyBody), pcReply("reply", `{"ports":`+tc.ports+`}`))
		got, err := capturePCStdout(t, func() error { return f.command("", append([]string{"port"}, tc.args...)...) })
		if err != nil || got != tc.want || !slices.Equal(f.paths, []string{defaultGate}) {
			t.Fatalf("%q: output %q, err %v, paths %v", tc.args, got, err, f.paths)
		}
		requirePortCalls(t, f, "status", tc.request)
	}
}

func TestPCPortRejectsUnconfirmedReply(t *testing.T) {
	stationTestHome(t)
	for _, raw := range []string{
		`null`, `[]`, `{}`, `{"ports":null}`, `{"ports":[null]}`, `{"ports":[true]}`, `{"ports":["1"]}`,
		`{"ports":[1.0]}`, `{"ports":[65536]}`, `{"ports":[-1]}`, `{"ports":[0]}`,
		`{"ports":[3,2]}`, `{"ports":[2,2]}`, `{"ports":[1,2,3,4,5,6,7,8,9]}`,
		`{"ports":[1],"Ports":[]}`, `{"ports":[1],"ports":[]}`, `{"ports":[1],"error":"refused"}`,
	} {
		f := portFixture(t, pcReply("reply", portReadyBody), pcReply("reply", raw))
		got, err := capturePCStdout(t, func() error { return f.command("", "port", "--json") })
		if pcExitCode(err) != 1 || got != "" {
			t.Fatalf("%s: got %q, err %v", raw, got, err)
		}
	}
	for _, tc := range []struct {
		args        []string
		ports, want string
	}{
		{[]string{"42", "--json"}, "[43]", "算力站未确认开启端口，请用 pc port 查看"},
		{[]string{"42", "--关"}, "[41,42]", "算力站未确认关闭端口，请用 pc port 查看"},
	} {
		f := portFixture(t, pcReply("reply", portReadyBody), pcReply("reply", `{"ports":`+tc.ports+`}`))
		got, err := capturePCStdout(t, func() error { return f.command("", append([]string{"port"}, tc.args...)...) })
		if pcExitCode(err) != 1 || got != "" || err.Error() != tc.want {
			t.Fatalf("%v: got %q, err %v", tc.args, got, err)
		}
	}
}

func TestPCPortStatusAndPermission(t *testing.T) {
	stationTestHome(t)
	const basic = `"online":true,"effective":["native"]`
	for _, tc := range []struct {
		body string
		code int
		msg  string
	}{
		{`{"online":false}`, 3, "本地算力站不在线"},
		{`{"online":true,"paused":true}`, 1, "本地算力站已暂停"},
		{`{"online":true,"effective":[],"server":["native"],"set":["native"]}`, 1, "电脑上没同意"},
		{`{` + basic + `,"vm_web_sharing":false}`, 1, "电脑主人没有打开"},
		{`{` + basic + `}`, 1, "版本过旧"},
		{`{` + basic + `,"vm_port_supported":true,"vm_state":"running","stream_connected":true}`, 1, "不支持虚拟机流连接"},
		{`{` + basic + `,"vm_web_sharing":0}`, 1, "状态回复无效"},
		{`{` + basic + `,"vm_port_supported":null}`, 1, "状态回复无效"},
		{`{` + basic + `,"vm_port_supported":true,"VM_WEB_SHARING":false}`, 1, "状态回复无效"},
		{`{` + basic + `,"vm_port_supported":false,"vm_port_supported":true}`, 1, "状态回复无效"},
		{strings.Replace(portReadyBody, `"stream_connected"`, `"STREAM_CONNECTED"`, 1), 1, "状态回复无效"},
		{strings.Replace(portReadyBody, `"running"`, `"stopping"`, 1), 1, "正在关机"},
		{strings.Replace(portReadyBody, `"running"`, `"error"`, 1), 1, "尚未就绪"},
	} {
		f := portFixture(t, pcReply("reply", tc.body))
		err := f.command("", "port", "42")
		if pcExitCode(err) != tc.code || !strings.Contains(err.Error(), tc.msg) {
			t.Fatalf("%s: %v", tc.body, err)
		}
		requirePortCalls(t, f, "status")
	}
	for _, extra := range []string{"", `,"vm_web_sharing":null`, `,"vm_web_sharing":true`} {
		st := pcReply("reply", `{`+basic+`,"vm_port_supported":true,"vm_state":"off"`+extra+`}`)
		for _, args := range [][]string{{"port"}, {"port", "42", "--关"}} {
			f := portFixture(t, st, pcReply("reply", `{"ports":[]}`))
			if err := f.command(syntheticMulti, args...); err != nil || !slices.Equal(f.paths, []string{defaultGate}) || f.calls[1]["t"] != "port" {
				t.Fatalf("list/close booted VM or contacted a different station: %v %v", f.paths, err)
			}
		}
	}
}

func testPortClock(t *testing.T) func() time.Duration {
	t.Helper()
	prev := currentPortClock
	_, now, sleep := fakeVMClock()
	start := now()
	currentPortClock = portClock{now: now, sleep: sleep}
	t.Cleanup(func() { currentPortClock = prev })
	return func() time.Duration { return now().Sub(start) }
}

func TestPCPortBootAdmission(t *testing.T) {
	stationTestHome(t)
	ack := pcReply("reply", "{}")
	ready := portStatusFrame("running", true)
	waiting := portStatusFrame("starting", false)
	open := pcReply("reply", `{"ports":[42]}`)
	rate := pcReply("error", `{"code":"busy","msg":"每秒请求过多，请稍后再试"}`)
	revoked := pcReply("reply", `{"online":true,"effective":["native"],"vm_port_supported":true,"vm_web_sharing":false}`)
	for _, tc := range []struct {
		name    string
		replies []proto.Msg
		delay   time.Duration
		msg     string
	}{
		{"late ready", []proto.Msg{waiting, ack, waiting, ready, open}, 500 * time.Millisecond, ""},
		{"exact rate refusal", []proto.Msg{portStatusFrame("off", false), rate, rate, ack, ready, open}, 2 * time.Second, ""},
		{"rate exhausted", []proto.Msg{waiting, rate, rate, rate}, 2 * time.Second, "每秒请求过多"},
		{"ordinary busy", []proto.Msg{waiting, pcReply("error", `{"code":"busy","msg":"任务忙"}`)}, 0, "任务忙"},
		{"contradictory refusal", []proto.Msg{waiting, pcReply("error", `{"code":"busy","msg":"每秒请求过多，请稍后再试","done":true}`)}, 0, "算力站请求失败"},
		{"revoked while booting", []proto.Msg{portStatusFrame("configuring", false), ack, revoked}, 0, "电脑主人没有打开"},
		{"pending stream", []proto.Msg{portStatusFrame("running", false), portStatusFrame("running", false)}, 0, "pc vm connect"},
		{"stream arrived", []proto.Msg{portStatusFrame("running", false), ready, open}, 0, ""},
		{"revoked before stream", []proto.Msg{portStatusFrame("running", false), revoked}, 0, "电脑主人没有打开"},
		{"no acknowledgement", []proto.Msg{waiting, pcReply("reply", "null")}, 0, "回复不对"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			elapsed := testPortClock(t)
			f := portFixture(t, tc.replies...)
			err := f.command("", "port", "42")
			if (err == nil) != (tc.msg == "") || err != nil && !strings.Contains(err.Error(), tc.msg) || elapsed() != tc.delay || !slices.Equal(f.paths, []string{defaultGate}) {
				t.Fatalf("%v, delay %v, err %v", f.paths, elapsed(), err)
			}
			for i, call := range f.calls {
				if call["t"] == "port" && (err != nil || i != len(tc.replies)-1) {
					t.Fatalf("early/repeated port request %d", i)
				}
			}
		})
	}
	for _, arrives := range []bool{true, false} {
		elapsed := testPortClock(t)
		replies := []proto.Msg{waiting, ack}
		for range 24 {
			replies = append(replies, waiting)
		}
		if arrives {
			replies = append(replies, ready, open)
		} else {
			replies = append(replies, waiting)
		}
		f := portFixture(t, replies...)
		err := f.command("", "port", "42")
		if elapsed() != 12*time.Second || (err == nil) != arrives || f.calls[1]["t"] != "vm.ensure" {
			t.Fatalf("arrival %t, delay %v, err %v", arrives, elapsed(), err)
		}
	}
}

func TestPCPortFinalCommandNeverRetried(t *testing.T) {
	stationTestHome(t)
	elapsed := testPortClock(t)
	for _, tc := range []struct {
		reply proto.Msg
		code  int
		msg   string
	}{
		{proto.Msg{T: "disconnect"}, 3, "pc port"},
		{pcReply("error", `{"code":"busy","msg":"每秒请求过多，请稍后再试"}`), 1, "每秒请求过多"},
		{pcReply("error", `{"code":"disabled","msg":"拒绝\u202e"}`), 1, "拒绝?"},
		{proto.Msg{T: "reply", ID: 99, Body: json.RawMessage(`{"ports":[42]}`)}, 1, "编号不一致"},
	} {
		f := portFixture(t, portStatusFrame("running", true), tc.reply)
		err := f.command("", "port", "42")
		if pcExitCode(err) != tc.code || !strings.Contains(err.Error(), tc.msg) || elapsed() != 0 {
			t.Fatalf("%v: %v", tc.reply, err)
		}
		requirePortCalls(t, f, "status", `{"op":"open","port":42}`)
	}
}
