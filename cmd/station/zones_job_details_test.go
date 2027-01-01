package main

import (
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/station"
)

func TestAssistantJobsDetailFields(t *testing.T) {
	task := "查\n" + strings.Repeat("询", 78)
	step := "\x1b中" + strings.Repeat("🧪", 118)
	message := "\u202e" + strings.Repeat("单", 299)
	fixed := station.JobSummary{ActiveJob: proto.ActiveJob{ID: "j_1", Task: task + "落", State: "running"}, Step: step + "弃", Message: message + "末"}
	vm := station.JobSummary{ActiveJob: proto.ActiveJob{ID: "vm-2", Task: pcExecTask, State: "queued"}}
	want := "j_1  查?" + strings.Repeat("询", 78) + "  运行中  ?中" + strings.Repeat("🧪", 118) + "  ?" + strings.Repeat("单", 299) + "\nvm-2  虚拟机命令  排队中"
	if out, ok := pcSummaryLines([]station.JobSummary{fixed, vm}); !ok || out != want {
		t.Fatalf("unexpected fields %q", out)
	}
	for _, invalid := range []proto.ActiveJob{
		{ID: "a\nb", Task: "自检", State: "done"},
		{ID: "b", Task: "", State: "done"},
		{ID: "c", Task: "自检", State: "unknown"},
	} {
		if text, ok := pcSummaryLines([]station.JobSummary{fixed, {ActiveJob: invalid}}); ok || text != "" {
			t.Fatalf("partial list %q for %v", text, invalid)
		}
	}
}

func TestAssistantJobsFailureBeforeCollection(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantFolderTurn(f, "codex", "样本.csv", "a,b\n1\n")
	other := assistantFolderTurn(f, "claude", "另一份.txt", "独立附件")
	sub := f.send(pcObservation(sent, "run", "表格查询", nativeInput+"样本.csv", "SELECT * FROM 表", "--bg"), "submitted")
	job := sub["job"].(string)
	awaitCancelState(t, f.z.slots[1], job, "failed")
	q := pcObservation(sent, "jobs")
	events := len(f.z.history.Events)
	details := f.send(q, "jobs")
	text, _ := details["stdout"].(string)
	active, ok := details["jobs"].([]proto.ActiveJob)
	if !ok || len(active) != 1 || active[0] != (proto.ActiveJob{ID: job, Task: "表格查询", State: "failed"}) ||
		len(details) != 6 || details["exit_code"] != 0 || !strings.HasPrefix(text, job+"  表格查询  失败  ") ||
		!strings.Contains(text, "列数一致") || strings.ContainsAny(text, "\r\n") || len(f.z.history.Events) != events {
		t.Fatal("missing summary or list had side effects", details)
	}
	expectAssistantJobs(f, pcObservation(other, "jobs"), 1)
	expectAssistantJobs(f, zoneInput{Op: "jobs"}, 1, job)
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(q)
	expectAssistantJobs(f, zoneInput{Op: "jobs"}, 1)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	if again := f.send(q, "jobs"); again["stdout"] != text {
		t.Fatal("summary changed on reopen", again)
	}
	w := pcObservation(sent, "wait", job)
	got := f.send(w, "failed")
	if got["exit_code"] != 1 || got["stdout"] != text || got["path"] != nil {
		t.Fatal("list and wait should agree on failure", got)
	}
	f.reject(w)
	if after := f.send(q, "jobs"); after["stdout"] != text {
		t.Fatal("summary disappeared on wait", after)
	}
	expectAssistantJobs(f, pcObservation(other, "jobs"), 1)
}
