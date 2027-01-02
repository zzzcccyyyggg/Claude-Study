package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

func TestPCExecClosedByDefault(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		f := vmRouteFlow(t, enabled)
		sent := assistantVMSent(f, "own", "主控", "测试文件", 0)
		for _, op := range []string{"pc-exec", "pc-tool-wait", "pc-exec-cancel"} {
			f.reject(zoneInput{Op: op, ID: sent["id"].(string), Params: []string{"true"}})
		}
		for _, argv := range [][]string{{}, {"--在", "in", "--", "sha256sum", "同名.txt"}, {"--在", "foreign", "pwd"},
			{"wc", "-c", "同名.txt"}, {"echo", "a\nb"}, {"-e", "MODE=sample", "true"}, {"--", "unlisted"}, {"--", "sleep", "31"}} {
			f.reject(pcObservation(sent, append([]string{"exec"}, argv...)...))
		}
		req := pcObservation(sent, "exec", "true")
		if !enabled {
			f.reject(req)
		}
		req.PC.Handle += "other"
		f.reject(req)
		if len(f.z.slots) != 0 {
			t.Fatal("a rejected check started a station")
		}
	}
}

func TestPCExecAssistantProcesses(t *testing.T) {
	f := vmRouteFlow(t, true)
	f.z.processes = true
	raw := "核验甲\n"
	a := assistantVMSent(f, "exec", "主控", raw, 0)
	f.send(pcObservation(a, "sync", syncInput), "pc-sync")
	s := f.z.slots[1]
	if s == nil || s.worker == nil || s.gateway.LocalStatus().VMExecSupported {
		t.Fatal("not a separate restricted station")
	}
	st := s.pcStageFor(a["id"].(string))
	if st == nil || st.project == "" || st.project == "in" {
		t.Fatal("missing private project")
	}
	for _, c := range []struct {
		args []string
		want string
		rc   int
	}{
		{[]string{"--在", "in", "pwd"}, pcSyncDir, 0},
		{[]string{"--在", "in", "--", "wc", "-c", "同名.txt"}, "10 同名.txt", 0},
		{[]string{"--超时", "1", "--在", "in", "--", "sha256sum", "同名.txt"}, digestFile([]byte(raw)) + "  同名.txt", 0},
		{[]string{"pwd"}, "/home/dev", 0},
		{[]string{"true"}, "", 0},
		{[]string{"false"}, "", 1},
		{[]string{"echo", "只读", "示例"}, "只读 示例", 0},
	} {
		got := f.send(pcObservation(a, append([]string{"exec"}, c.args...)...), "completed")
		b, _ := json.Marshal(got)
		if strings.Contains(string(b), st.project) || got["stdout"] != c.want || got["exit_code"] != c.rc || got["fixture"] != true ||
			!strings.Contains(got["stderr"].(string), pcExecTask) {
			t.Fatal("bad private receipt", c.args, got)
		}
		re := f.send(pcObservation(a, "wait", got["job"].(string)), "completed")
		if re["stdout"] != c.want || re["state"] != got["state"] || strings.Contains(re["stderr"].(string), pcExecTask) {
			t.Fatal(re)
		}
	}
	f.reject(pcObservation(a, "exec", "--在", st.project, "pwd"))
	if jobs := f.send(zoneInput{Op: "jobs"}, "jobs")["jobs"].([]proto.ActiveJob); len(jobs) > 0 {
		t.Fatal("public job leak", jobs)
	}
}

func TestPCExecLiveRevoke(t *testing.T) {
	f := vmRouteFlow(t, true)
	a := assistantVMSent(f, "timer", "主控", "任务", 0)
	b := assistantVMSent(f, "foreign", "乙方", "查单", 0)
	x := f.send(pcObservation(a, "exec", "--bg", "--", "sleep", "30"), "submitted")
	id := x["job"].(string)
	if !slices.Equal(x["requests"].([]string), []string{"status", "vm.ensure", "status", "exec"}) {
		t.Fatal(x)
	}
	f.reject(pcObservation(b, "cancel", id))
	f.reject(pcObservation(b, "wait", id))
	f.reject(pcObservation(a, "vm", "stop"))
	q := pcObservation(a, "wait", id)
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
	f.reject(q)
	f.reject(pcObservation(a, "cancel", id))
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task","native"]}`, 200)
	// A permission grant does not boot a guest. A failed wait must
	// neither consume the cancelled job nor wake the station.
	f.reject(q)
	if f.z.slots[1].gateway.LocalStatus().VMState != "off" {
		t.Fatal("grant or wait unexpectedly woke the guest")
	}
	boot := f.send(pcObservation(a, "exec", "true"), "completed")
	steps, ok := boot["requests"].([]string)
	if !ok || len(steps) < 5 || !slices.Equal(steps[:5], []string{"status", "vm.ensure", "status", "exec", "exec.read"}) {
		t.Fatal("explicit boot missing", boot)
	}
	result := f.send(q, "completed")
	if result["state"] != "cancelled" || result["exit_code"] != 1 || !strings.Contains(result["stderr"].(string), "（已取消）") {
		t.Fatal(result)
	}
	if f.send(pcObservation(a, "cancel", id), "pc-exec-cancel")["state"] != "cancelled" {
		t.Fatal("terminal state changed")
	}
	f.send(pcObservation(a, "vm", "stop"), "pc-vm-stop")
	f.reject(q)
	if f.z.slots[1].gateway.LocalStatus().VMState != "off" {
		t.Fatal("wait woke station")
	}
}

func TestPCExecMixedReceipts(t *testing.T) {
	f := vmRouteFlow(t, true)
	a := assistantVMSent(f, "one", "主控", "工具链", 0)
	receipt := f.send(pcObservation(a, "toolchain", "list"), "pc-toolchain")
	first := f.send(pcObservation(a, "exec", "--bg", "true"), "submitted")
	second := f.send(pcObservation(a, "exec", "--bg", "false"), "submitted")
	f.reject(pcObservation(a, "cancel", receipt["job"].(string)))
	for _, s := range []row{second, first} {
		r := f.send(pcObservation(a, "wait", s["job"].(string)), "completed")
		if (s["job"] == first["job"]) != (r["state"] == "done") {
			t.Fatal(r)
		}
	}
	if f.send(pcObservation(a, "wait", receipt["job"].(string)), "pc-tool-wait")["stdout"] != receipt["stdout"] {
		t.Fatal("lost tool output")
	}
	mine := f.send(pcObservation(a, "jobs"), "jobs")["jobs"].([]proto.ActiveJob)
	if len(mine) != 3 || mine[0].ID != second["job"] || mine[1].ID != first["job"] || mine[2].ID != receipt["job"] {
		t.Fatal(mine)
	}
}

func TestPCExecOutputContinuity(t *testing.T) {
	job := proto.ActiveJob{ID: "vm-job", Task: pcExecTask, State: "running"}
	i := 0
	parts := []string{
		`{"offset":0,"next":0}`,
		`{"offset":0,"next":2,"data":"5Lg="}`,
		`{"offset":2,"next":4,"data":"reQ="}`,
		`{"offset":8,"next":10,"data":"5Lg=","done":true,"exit":{"code":0,"id":"vm-job","durationMs":250,"trackedChanges":{"paths":["a","b"],"incomplete":true}}}`,
	}
	out, err := pcReadToolOutput(&zoneTurn{id: "test", work: "w"}, 1, "pc-exec", job, new(labTask), func(q vmproto.ExecRead, r *pcReadOutput) error {
		if i >= len(parts) || q.Offset != []int64{0, 0, 2, 4}[i] {
			t.Fatal(i, q)
		}
		i++
		return json.Unmarshal([]byte(parts[i-1]), r)
	})
	if err != nil || out["stdout"] != "中�" || !strings.Contains(out["stderr"].(string), "较早的 4 字节输出已轮换") ||
		!strings.Contains(out["stderr"].(string), "  \"a\"\n  \"b\"\n部分同步文件未能核对") {
		t.Fatal(out, err)
	}
	for _, raw := range []string{`{}`, `{"paths":[]}`, `null`} {
		if len(pcTrackedChanges(json.RawMessage(raw))) > 0 {
			t.Fatal(raw)
		}
	}
	for _, raw := range []string{`{"paths":null}`, `{"paths":["b","a"]}`, `{"paths":["../a"]}`, `{"paths":["a","a"]}`, `{"incomplete":0}`} {
		if !slices.Equal(pcTrackedChanges(json.RawMessage(raw)), []string{"未能核对项目变更清单"}) {
			t.Fatal(raw)
		}
	}
}

func TestPCExecPrivateDirectoryExit(t *testing.T) {
	st := &pcStage{request: "a", project: "private-owner"}
	_, check, ok := pcBindCheck(st, station.NativeCommand{Project: "in", Argv: []string{"pwd"}})
	if !ok || check.privateDir == "" {
		t.Fatal("missing private project")
	}
	for _, tc := range []struct {
		state, text, exit, want string
	}{
		{"cancelled", check.privateDir + "\n", `{"id":"vm-job","code":0,"cancelled":true,"durationMs":2}`, ""},
		{"failed", check.privateDir[:len(check.privateDir)-2], `{"id":"vm-job","code":1,"durationMs":2}`, ""},
		{"done", check.privateDir + "\n", `{"id":"vm-job","code":0,"durationMs":2}`, pcSyncDir},
	} {
		r := pcToolReceipt{check: check, job: proto.ActiveJob{ID: "vm-job", Task: pcExecTask, State: "running"}}
		// Keep the output and exit in distinct frames, as when cancellation
		// arrives between the child's write and the reaper recording its exit.
		out, err := pcReadToolOutput(&zoneTurn{id: "a", work: "w"}, 1, "pc-tool-wait", r.job, new(labTask), func(q vmproto.ExecRead, frame *pcReadOutput) error {
			end := int64(len(tc.text))
			frame.Offset, frame.Next = &q.Offset, &end
			if q.Offset == 0 {
				frame.Data = []byte(tc.text)
				return nil
			}
			frame.Done = true
			return json.Unmarshal([]byte(tc.exit), &frame.Exit)
		})
		if err != nil || out["stdout"] != strings.TrimSuffix(tc.text, "\n") {
			t.Fatal(tc.state, out, err)
		}
		got, err := r.finishCheck(out)
		if err != nil || got["stdout"] != tc.want || got["state"] != tc.state || r.job.State != tc.state {
			t.Fatal(tc.state, got, err)
		}
	}
	r := pcToolReceipt{check: check}
	if out, err := r.finishCheck(row{"state": "done", "stdout": "/home/dev/项目/other"}); err == nil || out != nil {
		t.Fatal("accepted another private directory")
	}
}

func TestPCExecPrivateBinding(t *testing.T) {
	st := &pcStage{request: "a", project: "owner", guests: map[string]pcVMFile{pcSyncDir + "/a.txt": {private: syncGuestPath("other", "a.txt"), meta: pcStagedFile{digest: digestFile([]byte("abc")), size: 3}}}}
	cmd := station.NativeCommand{Project: "in", Argv: []string{"wc", "-c", "a.txt"}}
	if _, _, ok := pcBindCheck(st, cmd); ok {
		t.Fatal("substituted owner")
	}
	data := st.guests[pcSyncDir+"/a.txt"]
	data.private = syncGuestPath("owner", "a.txt")
	st.guests[pcSyncDir+"/a.txt"] = data
	c, exp, ok := pcBindCheck(st, cmd)
	if !ok || c.Project != "owner" || exp.stdout != "3 a.txt" {
		t.Fatal("binding", ok, c, exp)
	}
}
