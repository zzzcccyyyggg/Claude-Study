package vmagent

import (
	"strings"
	"testing"
	"wscompute/proto"
	"wscompute/station"
)

// Hold the sole folder lane so cancellation never races with a tiny file.
func TestLiteralScriptTierQueue(t *testing.T) {
	f := newTestFolder(t, -1)
	j := NewFixedJobs(f, 2)
	defer j.Close()
	f.lane <- struct{}{}
	fixed, err := j.submit(station.TaskRequest{Task: "自检"})
	if err != nil {
		t.Fatal(err)
	}
	programs := []station.ScriptCommand{{Program: "项目/a/hello.py"}, {Program: "项目/b/hello.js"}, {Program: "项目/c/hello.py"}}
	ask := func(kind string, v any, success bool) proto.Msg {
		t.Helper()
		m, e := proto.NewMsg(kind, 2, v)
		if e != nil {
			t.Fatal(e)
		}
		r, e := j.Handle(t.Context(), m)
		if e != nil || r.ID != m.ID || (r.T == "reply") != success {
			t.Fatal(kind, e, r.T, string(r.Body))
		}
		return r
	}
	q := station.ScriptBatch{Parallel: 1, Programs: programs}
	var group struct{ Jobs []station.JobInfo }
	if ask("script", q, true).Decode(&group) != nil || len(group.Jobs) != 3 {
		t.Fatal(group)
	}
	for i, job := range group.Jobs {
		if station.ValidateLiteralJob(job) != nil || i == 0 && job.State != "running" || i > 0 && job.State != "queued" {
			t.Fatal(job)
		}
	}
	var cancelled station.JobInfo
	if ask("cancel", station.TaskAction{ID: group.Jobs[1].ID}, true).Decode(&cancelled) != nil || cancelled.State != "cancelled" || station.ValidateLiteralJob(cancelled) != nil {
		t.Fatal(cancelled)
	}
	j.SetPermissions(true, false)
	if got := j.List(false); len(got) != 1 || got[0].ID != fixed.info.ID {
		t.Fatal(got)
	}
	ask("script", q, false)
	for _, job := range group.Jobs {
		for _, op := range []string{"wait", "cancel"} {
			ask(op, station.TaskAction{ID: job.ID}, false)
		}
	}
	for _, r := range j.rows[1:] {
		got := waitFixed(t, r)
		if got.State != "cancelled" || station.ValidateLiteralJob(got) != nil {
			t.Fatal(got)
		}
	}
	<-f.lane
	if waitFixed(t, fixed).State != "done" {
		t.Fatal("task tier affected by script revocation")
	}
	j.SetPermissions(false, true)
	ask("wait", station.TaskAction{ID: fixed.info.ID}, false)
	ask("cancel", station.TaskAction{ID: fixed.info.ID}, false)
	ask("run", station.TaskRequest{Task: "自检"}, false)
	ask("run", station.TaskRequest{Task: "受控程序", Args: []string{programs[0].Program}}, false)
	for _, job := range group.Jobs {
		var info station.JobInfo
		if ask("wait", station.TaskAction{ID: job.ID}, true).Decode(&info) != nil || info.State != "cancelled" || info.ID != job.ID {
			t.Fatal(info)
		}
	}
	if len(j.List(false)) != 3 {
		t.Fatal("regrant changed history")
	}
}

func TestFixedJobsRejectZeroID(t *testing.T) {
	f := newTestFolder(t, -1)
	j := NewFixedJobs(f, 1)
	defer j.Close()
	m, err := proto.NewMsg("run", 0, station.TaskRequest{Task: "自检"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := j.Handle(t.Context(), m)
	var body proto.ErrorBody
	if err != nil || out.T != "error" || out.ID != 0 || out.Decode(&body) != nil || body.Code != "badrequest" {
		t.Fatalf("zero-ID job request accepted: out=%#v err=%v body=%#v", out, err, body)
	}
}

func TestFixedJobsNormalizesNilContext(t *testing.T) {
	f := newTestFolder(t, -1)
	j := NewFixedJobs(f, 1)
	defer j.Close()
	m, err := proto.NewMsg("run", 1, station.TaskRequest{Task: "自检"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := j.Handle(nil, m)
	var info station.JobInfo
	if err != nil || out.ID != m.ID || out.Decode(&info) != nil || info.ID == "" {
		t.Fatalf("nil context job reply=%#v err=%v info=%#v", out, err, info)
	}
}

func TestLiteralScriptResults(t *testing.T) {
	f := newTestFolder(t, -1)
	j := NewFixedJobs(f, 1)
	defer j.Close()
	if e := f.desktop.Mkdir("项目/a", 0700); e != nil {
		t.Fatal(e)
	}
	for _, v := range []struct {
		name, src, stdout string
		exit              int
		truncated         bool
	}{
		{"hello.py", "print(\"单行\\n第二行\")", "单行\n第二行\n", 0, false},
		{"hello.js", "console.log(\"JS\");", "JS\n", 0, false},
		{"invalid.py", "print(1+1)", "", 1, false},
		{"concat.js", "console.log(\"x\"+\"y\")", "", 1, false},
		{"test.wasm", "\x00asm", "", 1, false},
		{"long.py", "print(\"" + strings.Repeat("测", 23000) + "\")", strings.Repeat("测", (64<<10)/3), 0, true},
	} {
		path := "项目/a/" + v.name
		if e := f.desktop.WriteFile(path, []byte(v.src), 0600); e != nil {
			t.Fatal(e)
		}
		req, _ := proto.NewMsg("script", 1, station.ScriptCommand{Program: path})
		reply, e := j.Handle(t.Context(), req)
		var result station.JobInfo
		if e != nil || reply.Decode(&result) != nil || station.ValidateLiteralJob(result) != nil {
			t.Fatal(e, result)
		}
		got := waitFixed(t, j.rows[len(j.rows)-1])
		if station.ValidateLiteralJob(got) != nil || got.ID != result.ID || got.State != "done" || got.Script.Exit != v.exit || got.Script.Stdout != v.stdout || got.Script.Truncated != v.truncated {
			t.Fatal(v.name, got.State)
		}
	}
}
