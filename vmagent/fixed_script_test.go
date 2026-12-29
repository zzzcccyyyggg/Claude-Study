package vmagent

import (
	"strings"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

func TestScriptBatchQueueAndIsolation(t *testing.T) {
	f := newTestFolder(t, -1)
	j := NewFixedJobs(f, 4)
	defer j.Close()
	for _, p := range []string{"项目/a", "项目/b", "项目/c"} {
		if e := f.desktop.Mkdir(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	programs := []station.ScriptCommand{{Program: "项目/a/a.js"}, {Program: "项目/b/b.py"}, {Program: "项目/c/c.py"}}
	for i, v := range []string{`console.log("仅文字");`, `print("第二个")`, `print("a");print("b")`} {
		if e := f.desktop.WriteFile(programs[i].Program, []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
	}
	f.lane <- struct{}{}
	req, _ := proto.NewMsg("script", 17, station.ScriptBatch{Parallel: 1, Programs: programs})
	response, e := j.Handle(t.Context(), req)
	var b struct{ Jobs []station.JobInfo }
	if e != nil || response.Decode(&b) != nil || len(b.Jobs) != 3 || b.Jobs[0].State != "running" || b.Jobs[1].State != "queued" || b.Jobs[2].State != "queued" {
		t.Fatal(e, b)
	}
	if _, e := j.action(b.Jobs[1].ID, true); e != nil {
		t.Fatal(e)
	}
	<-f.lane
	for _, v := range j.rows {
		select {
		case <-v.done:
		case <-time.After(3 * time.Second):
			t.Fatal("timeout")
		}
	}
	first := j.rows[0].info.Script
	last := j.rows[2].info.Script
	if first == nil || first.Stdout != "仅文字\n" || j.rows[1].info.State != "cancelled" || last == nil || last.Exit != 1 || !strings.Contains(last.Error, "未执行") {
		t.Fatal(first, last)
	}
}
func TestQueueAtomicReservation(t *testing.T) {
	f := newTestFolder(t, -1)
	f.lane <- struct{}{}
	j := NewFixedJobs(f, 1)
	defer j.Close()
	q := station.TaskRequest{Task: "自检"}
	for range station.FixedHistory - 1 {
		if _, e := j.submit(q); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := j.enqueue([]station.TaskRequest{q, q}, nil); e == nil || len(j.List(false)) != station.FixedHistory-1 {
		t.Fatal("partial batch accepted")
	}
}
