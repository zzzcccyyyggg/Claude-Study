package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"wscompute/proto"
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
