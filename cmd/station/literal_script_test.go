package main

import (
	"archive/zip"
	"bytes"
	"slices"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

// Use the actual local handshake, ZIP extractor, policy dispatcher and
// FixedJobs queue. Only literal text is recognized inside the fixture.
func TestLocalLiteralScript(t *testing.T) {
	ctx, s := localFileGuest(t)
	var buffer bytes.Buffer
	w := zip.NewWriter(&buffer)
	for _, v := range []struct{ name, body string }{
		{"alpha/hello.py", "print(\"你好\")"},
		{"beta/hello.js", "console.log(\"第二项\");"},
		{"other/unsupported.py", "print(1+2)"},
	} {
		f, err := w.Create(v.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(v.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	unpack, e := s.run(ctx, "ZIP解包", []labFile{{Name: "test.zip", Data: buffer.Bytes()}})
	if e != nil || unpack.State != "done" {
		t.Fatal(unpack, e)
	}
	dir := "成果/unpacked-" + unpack.ID + "/"
	one := station.ScriptCommand{Program: dir + "alpha/hello.py", Args: []string{"参数"}}
	var first station.JobInfo
	if s.call(&labTask{}, "script", one, &first) == nil {
		t.Fatal("script available before manager grant")
	}
	change := func(tiers ...string) {
		t.Helper()
		if e := s.gateway.SetLocalVMFileTiers(tiers); e != nil {
			t.Fatal(e)
		}
		if st := s.gateway.LocalStatus(); !slices.Equal(st.Effective, tiers) || st.VMState != "off" {
			t.Fatal(st)
		}
	}
	change("task", "script", "native")
	if err := s.configure(ctx, proto.WorkspaceRegion{Timezone: "UTC", Locale: "C.UTF-8"}); err != nil {
		t.Fatal(err)
	}
	if e = s.call(&labTask{}, "script", one, &first); e != nil || station.ValidateLiteralJob(first) != nil {
		t.Fatal(e, first)
	}
	wait := func(id string) station.JobInfo {
		t.Helper()
		for range 12 {
			var current station.JobInfo
			if err := s.call(&labTask{}, "wait", station.TaskAction{ID: id}, &current); err != nil || station.ValidateLiteralJob(current) != nil || current.ID != id {
				t.Fatal(current, err)
			}
			if !slotJobPending(current.State) {
				return current
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("script did not complete")
		return station.JobInfo{}
	}
	if j := wait(first.ID); j.State != "done" || j.Script.Stdout != "你好\n" {
		t.Fatal(j)
	}
	change("task", "script")
	if err := s.configure(ctx, proto.WorkspaceRegion{Timezone: "Asia/Shanghai", Locale: "zh_CN.UTF-8"}); err != nil {
		t.Fatal(err)
	}
	var batch struct{ Jobs []station.JobInfo }
	duplicate := station.ScriptBatch{Parallel: 1, Programs: []station.ScriptCommand{one, one}}
	if s.call(&labTask{}, "script", duplicate, &batch) == nil {
		t.Fatal("same directory batch")
	}
	q := station.ScriptBatch{Parallel: 2, Programs: []station.ScriptCommand{
		{Program: dir + "beta/hello.js"}, {Program: dir + "other/unsupported.py"}, {Program: dir + "missing/hello.py"}}}
	if err := s.call(&labTask{}, "script", q, &batch); err != nil || len(batch.Jobs) != 3 {
		t.Fatal(batch, err)
	}
	for i, j := range batch.Jobs {
		if station.ValidateLiteralJob(j) != nil {
			t.Fatal(j)
		}
		result := wait(j.ID)
		switch i {
		case 0:
			if result.State != "done" || result.Script.Stdout != "第二项\n" {
				t.Fatal(result)
			}
		case 1:
			if result.State != "done" || result.Script.Exit != 1 || result.Script.Error != station.LiteralUnsupported {
				t.Fatal(result)
			}
		case 2:
			if result.State != "failed" || result.Script != nil {
				t.Fatal(result)
			}
		}
	}
	list := func(want ...string) {
		t.Helper()
		var r struct{ Jobs []proto.ActiveJob }
		if err := s.call(&labTask{}, "jobs", struct{}{}, &r); err != nil {
			t.Fatal(err)
		}
		if len(r.Jobs) != len(want) {
			t.Fatal(r.Jobs, want)
		}
		for i, id := range want {
			if r.Jobs[i].ID != id {
				t.Fatal(r.Jobs)
			}
		}
	}
	list(batch.Jobs[2].ID, batch.Jobs[1].ID, batch.Jobs[0].ID, first.ID, unpack.ID)
	change("task", "native")
	for _, op := range []string{"wait", "cancel"} {
		var reply station.JobInfo
		if s.call(&labTask{}, op, station.TaskAction{ID: first.ID}, &reply) == nil {
			t.Fatal(op, "accepted after revocation")
		}
	}
	list(unpack.ID)
	var fixed station.JobInfo
	if e := s.call(&labTask{}, "wait", station.TaskAction{ID: unpack.ID}, &fixed); e != nil || fixed.Unpacked == nil {
		t.Fatal(fixed, e)
	}
	if e := s.call(&labTask{}, "run", station.TaskRequest{Task: "受控程序", Args: []string{one.Program}}, &fixed); e == nil {
		t.Fatal("run accepted script")
	}
	if e := s.call(&labTask{}, "script", one, &fixed); e == nil {
		t.Fatal("revoked script tier")
	}
	change("task", "script", "native")
	var final station.JobInfo
	if e := s.call(&labTask{}, "cancel", station.TaskAction{ID: first.ID}, &final); e != nil || station.ValidateLiteralJob(final) != nil || final.State != "done" || final.Script.Stdout != "你好\n" {
		t.Fatal(final, e)
	}
}

func TestLocalLiteralScriptNotNegotiated(t *testing.T) {
	s, err := openLocalSlot()
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	s.gateway.EnableLocalScripts()
	if slices.Contains(s.gateway.LocalStatus().Station, "script") || s.gateway.SetLocalVMFileTiers([]string{"task", "script"}) == nil {
		t.Fatal("unexpected script tier")
	}
	var job station.JobInfo
	if err = s.call(&labTask{}, "script", station.ScriptCommand{Program: "项目/a/hello.py"}, &job); err == nil {
		t.Fatal(job)
	}
}
