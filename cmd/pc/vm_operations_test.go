package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

func TestPCVMCommandAdmission(t *testing.T) {
	stationTestHome(t)
	const base = `"online":true,"effective":["native"],"vm_state":"running","vm_files_supported":true`
	for _, raw := range []string{
		`{` + base + `,"online":false}`, `{` + base + `,"Paused":true}`, `{` + base + `,"paused":null}`,
		`{` + base + `,"vm_files_supported":true}`, `{` + base + `,"effective":[]}`, `null`, `[]`,
	} {
		f := pcFixture{t: t, replies: []proto.Msg{pcReply("reply", raw)}}
		if err := f.command("", "vm", "取", "file"); err == nil || f.calls[0]["t"] != "status" {
			t.Fatal("ambiguous status", raw, err)
		}
	}
	for _, args := range [][]string{{"vm", "connect", "extra"}, {"vm", "stop", "now"}, {"vm", "打开", "https://example.invalid"}, {"vm", "开", "http://localhost:00"}, {"vm", "放", "素材/ok", "../wrong"}, {"vm", "取", "a//b"}} {
		f := pcFixture{t: t}
		if err := f.command("", args...); pcExitCode(err) != 2 || len(f.paths) > 0 {
			t.Fatalf("invalid operands accessed a socket: %v %v %v", args, f.paths, err)
		}
	}
	for _, op := range []string{"取", "get"} {
		f := pcFixture{t: t, replies: []proto.Msg{
			pcReply("reply", `{`+base+`,"other":23}`),
			pcReply("reply", `{"path":"成果/file","bytes":0}`),
		}}
		if err := f.command("", "--json", "vm", op, "file"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPCVMFileInterruptPinned(t *testing.T) {
	stationTestHome(t)
	for _, name := range []string{"放", "取"} {
		t.Run(name, func(t *testing.T) {
			args := []string{name, "work/file"}
			if name == "放" {
				args = []string{name, "素材/input", "work/file"}
			}
			p, err := parseVMPlan(args)
			if err != nil {
				t.Fatal(err)
			}
			left, right := net.Pipe()
			defer right.Close()
			defer left.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			request := make(chan error, 1)
			go func() {
				defer cancel()
				_ = right.SetDeadline(time.Now().Add(5 * time.Second))
				m, err := proto.ReadMsg(right)
				if err != nil {
					request <- err
					return
				}
				var original station.VMFileRequest
				if m.Decode(&original) != nil || original != p.file || m.ID != 1 || name == "放" && m.T != "vm.files.put" || name == "取" && m.T != "vm.files.get" {
					request <- errors.New("initial copy request mismatch")
					return
				}
				// Interrupt only after the first pipe has received the exact request.
				cancel()
				_, err = proto.ReadMsg(right)
				if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
					request <- errors.New("copy not closed cleanly")
					return
				}
				request <- nil
			}()
			f := pcFixture{t: t, replies: []proto.Msg{pcReply("reply", `{"found":true}`)}}
			route := stationRoute{base: defaultGate, target: 2, dial: f.dial}
			err = p.copy(ctx, &client{conn: left, route: route.path(2)}, route, false)
			if pcExitCode(err) != 130 {
				t.Fatalf("cancel exit: %v", err)
			}
			calls := f.verify()
			if len(calls) != 1 || calls[0]["path"] != "/run/compute/gate-2.sock" || calls[0]["t"] != "vm.files.cancel" {
				t.Fatalf("wrong station or operation: %v", calls)
			}
			var body map[string]string
			if err := json.Unmarshal(calls[0]["body"].(json.RawMessage), &body); err != nil || len(body) != 1 || body["id"] != p.file.ID {
				t.Fatal("wrong copy ID", body)
			}
			if err := <-request; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPCVMFileInterruptReplies(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"found":true}`, "已请求取消复制"},
		{`{"found":false}`, "任务已结束或尚未启动，请核对目标文件"},
		{`{"found":false,"found":true}`, "连接已断开，取消未确认，请核对目标文件"},
		{`{}`, "连接已断开，取消未确认，请核对目标文件"},
		{`{"found":"true"}`, "连接已断开，取消未确认，请核对目标文件"},
	} {
		f := pcFixture{t: t, replies: []proto.Msg{pcReply("reply", tc.body)}}
		route := stationRoute{base: "/test/pinned.sock", target: 3, pinned: true, dial: f.dial}
		got := cancelVMCopy(route, strings.Repeat("d", 32))
		if calls := f.verify(); got != tc.want || len(calls) != 1 || calls[0]["path"] != route.base {
			t.Fatal(tc.body, got, calls)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if code := pcExitCode((vmPlan{}).copy(ctx, nil, stationRoute{}, false)); code != 130 {
		t.Fatal(code)
	}
}
