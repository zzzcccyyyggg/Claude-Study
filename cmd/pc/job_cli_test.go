package main

import (
	"net"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

func TestParseFixedRunArgs(t *testing.T) {
	q, background, err := parseFixedRunArgs([]string{"--bg", "自检"})
	if err != nil || !background || q.Task != "自检" || len(q.Args) != 0 {
		t.Fatalf("q=%#v background=%v err=%v", q, background, err)
	}
	q, background, err = parseFixedRunArgs([]string{"ZIP打包", "素材/a.txt", "--", "素材/b.txt"})
	if err != nil || background || q.Task != "ZIP打包" || len(q.Args) != 2 {
		t.Fatalf("q=%#v background=%v err=%v", q, background, err)
	}
	for _, args := range [][]string{{}, {"--unknown", "自检"}, {"ZIP打包", "a.txt"}} {
		if _, _, err := parseFixedRunArgs(args); err == nil {
			t.Fatalf("accepted invalid args %#v", args)
		}
	}
}

func TestFixedJobDoneStates(t *testing.T) {
	for _, state := range []string{"done", "failed", "cancelled"} {
		if !fixedJobDone(state) {
			t.Fatalf("%q should be terminal", state)
		}
	}
	for _, state := range []string{"queued", "running", "cancelling", ""} {
		if fixedJobDone(state) {
			t.Fatalf("%q should remain pending", state)
		}
	}
}

func TestRunFixedJobBackgroundWire(t *testing.T) {
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "run" {
			t.Errorf("request type %q", m.T)
		}
		var q station.TaskRequest
		if m.Decode(&q) != nil || q.Task != "自检" || len(q.Args) != 0 {
			t.Errorf("request body %#v", q)
		}
		r, _ := proto.NewMsg("reply", m.ID, station.JobInfo{ID: "job-1", Task: q.Task, State: "queued"})
		return r
	})
	defer c.close()
	if err := runFixedJob(c, []string{"--bg", "自检"}, true); err != nil {
		t.Fatal(err)
	}
}

func TestWaitFixedJobRejectsWrongReceiptID(t *testing.T) {
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "wait" {
			t.Errorf("request type %q", m.T)
		}
		r, _ := proto.NewMsg("reply", m.ID, station.JobInfo{ID: "other", State: "done"})
		return r
	})
	defer c.close()
	if _, err := waitFixedJob(c, "job-1", 1000000000); err == nil {
		t.Fatal("accepted a receipt for another job")
	}
}

func TestWaitFixedJobRejectsMalformedReceiptState(t *testing.T) {
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		r, _ := proto.NewMsg("reply", m.ID, station.JobInfo{ID: "job-1", Task: "自检", State: "mystery"})
		return r
	})
	defer c.close()
	if _, err := waitFixedJob(c, "job-1", time.Second); err == nil {
		t.Fatal("accepted an unknown fixed-job state")
	}
}

func TestRunFixedJobRejectsWrongTaskReceipt(t *testing.T) {
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		r, _ := proto.NewMsg("reply", m.ID, station.JobInfo{ID: "job-1", Task: "文件校验", State: "done"})
		return r
	})
	defer c.close()
	if err := runFixedJob(c, []string{"自检"}, true); err == nil {
		t.Fatal("accepted a receipt for a different task")
	}
}

func TestRunFixedJobRejectsVMScopedReceipt(t *testing.T) {
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		r, _ := proto.NewMsg("reply", m.ID, station.JobInfo{ID: testSafeVMJobID, Task: "自检", State: "done"})
		return r
	})
	defer c.close()
	if err := runFixedJob(c, []string{"自检"}, true); err == nil {
		t.Fatal("accepted a VM-scoped receipt as a fixed job")
	}
}

func TestWaitFixedJobRejectsMalformedVMReceiptID(t *testing.T) {
	if err := waitFixedJobCommand(&client{}, []string{"vm-bad"}, false); err == nil {
		t.Fatal("accepted malformed VM receipt ID")
	}
}

func TestCancelFixedJobWire(t *testing.T) {
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "cancel" {
			t.Errorf("request type %q", m.T)
		}
		var a station.TaskAction
		if m.Decode(&a) != nil || a.ID != "job-1" {
			t.Errorf("request body %#v", a)
		}
		r, _ := proto.NewMsg("reply", m.ID, station.JobInfo{ID: a.ID, Task: "自检", State: "cancelling"})
		return r
	})
	defer c.close()
	if err := cancelFixedJob(c, []string{"job-1"}, true); err != nil {
		t.Fatal(err)
	}
}

func TestCancelSafeExecWireAndIDValidation(t *testing.T) {
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "cancel" {
			t.Errorf("request type %q", m.T)
		}
		var a station.TaskAction
		if m.Decode(&a) != nil || a.ID != testSafeVMJobID {
			t.Errorf("request body %#v", a)
		}
		r, _ := proto.NewMsg("reply", m.ID, proto.ActiveJob{ID: a.ID, Task: "虚拟机命令", State: "cancelling"})
		return r
	})
	defer c.close()
	if err := cancelFixedJob(c, []string{testSafeVMJobID}, true); err != nil {
		t.Fatal(err)
	}
	if err := cancelFixedJob(&client{}, []string{"vm-bad"}, false); err == nil {
		t.Fatal("accepted malformed VM cancel ID")
	}
}

func TestRunFixedJobForegroundPollsUntilDone(t *testing.T) {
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
			var body any
			if i == 0 {
				body = station.JobInfo{ID: "job-2", Task: "自检", State: "running"}
			} else {
				body = station.JobInfo{ID: "job-2", Task: "自检", State: "done"}
			}
			r, _ := proto.NewMsg("reply", m.ID, body)
			if proto.WriteMsg(b, r) != nil {
				return
			}
		}
	}()
	c := &client{conn: a}
	if err := runFixedJob(c, []string{"自检"}, true); err != nil {
		t.Fatal(err)
	}
	c.close()
	<-done
}
