package main

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

const testSafeVMJobID = "vm-abcdefghijklmnopqrstuvwxyz"

func capturePCStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		return "", err
	}
	os.Stdout = w
	callErr := fn()
	_ = w.Close()
	os.Stdout = old
	b, readErr := io.ReadAll(r)
	_ = r.Close()
	if callErr != nil {
		return string(b), callErr
	}
	return string(b), readErr
}

func TestParseSafeExecArgs(t *testing.T) {
	q, err := parseSafeExecArgs([]string{"--bg", "--timeout", "12", "--", "echo", "hello"})
	if err != nil || !q.Bg || q.TimeoutSec != 12 || len(q.Argv) != 2 || q.Argv[0] != "echo" {
		t.Fatalf("q=%#v err=%v", q, err)
	}
	for _, args := range [][]string{
		{"sh", "-c", "echo bad"},
		{"--project", "demo", "pwd"},
		{"-e", "PATH=x", "pwd"},
		{"python", "x.py"},
		{"sleep", "31"},
		{"--timeout", "1801", "true"},
	} {
		if _, err := parseSafeExecArgs(args); err == nil {
			t.Fatalf("accepted unsafe exec args %#v", args)
		}
	}
}

func TestRunSafeExecBackgroundWire(t *testing.T) {
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "exec" {
			t.Errorf("request type %q", m.T)
		}
		var q station.NativeCommand
		if m.Decode(&q) != nil || !q.Bg || q.Project != "" || len(q.Env) != 0 || q.Argv[0] != "echo" {
			t.Errorf("request body %#v", q)
		}
		r, _ := proto.NewMsg("reply", m.ID, proto.ActiveJob{ID: testSafeVMJobID, Task: "虚拟机命令", State: "running"})
		return r
	})
	defer c.close()
	if _, err := capturePCStdout(t, func() error {
		return runSafeExec(c, []string{"--bg", "--", "echo", "hello"}, false)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRunSafeExecForegroundReadsSegments(t *testing.T) {
	a, b := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer b.Close()
		for i := 0; i < 2; i++ {
			m, err := proto.ReadMsg(b)
			if err != nil {
				return
			}
			var reply proto.Msg
			if i == 0 {
				reply, _ = proto.NewMsg("reply", m.ID, proto.ActiveJob{ID: testSafeVMJobID, Task: "虚拟机命令", State: "running"})
			} else {
				body := vmproto.ExecOutput{Offset: 0, Next: 5, Data: []byte("hello"), Done: true, Exit: &vmproto.ExecExit{ID: testSafeVMJobID, Code: 0}}
				reply, _ = proto.NewMsg("reply", m.ID, body)
			}
			if proto.WriteMsg(b, reply) != nil {
				return
			}
		}
	}()
	c := &client{conn: a}
	out, err := capturePCStdout(t, func() error {
		return runSafeExec(c, []string{"--", "echo", "hello"}, false)
	})
	c.close()
	<-done
	if err != nil || out != "hello" {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestWaitSafeExecReadsAndRejectsIDs(t *testing.T) {
	if err := waitSafeExec(&client{}, "vm-bad", false); err == nil {
		t.Fatal("accepted malformed VM job ID")
	}
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "exec.read" {
			t.Errorf("request type %q", m.T)
		}
		var q vmproto.ExecRead
		if m.Decode(&q) != nil || q.ID != testSafeVMJobID {
			t.Errorf("request body %#v", q)
		}
		r, _ := proto.NewMsg("reply", m.ID, vmproto.ExecOutput{Done: true, Exit: &vmproto.ExecExit{ID: q.ID, Code: 0}})
		return r
	})
	defer c.close()
	if _, err := capturePCStdout(t, func() error { return waitSafeExec(c, testSafeVMJobID, false) }); err != nil {
		t.Fatal(err)
	}
}

func TestSafeExecJSONReportShape(t *testing.T) {
	b, err := json.Marshal(safeExecReport{ID: testSafeVMJobID, Task: "虚拟机命令", State: "done", Code: 0, Stdout: "ok"})
	if err != nil || !strings.Contains(string(b), `"stdout":"ok"`) {
		t.Fatal(string(b), err)
	}
}
