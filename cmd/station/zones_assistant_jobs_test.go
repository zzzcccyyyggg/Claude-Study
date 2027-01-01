package main

import (
	"slices"
	"strings"
	"testing"

	"wscompute/proto"
)

func expectAssistantJobs(f *collectionFlow, q zoneInput, slot int, ids ...string) {
	f.t.Helper()
	n, stations := len(f.z.history.Events), len(f.z.slots)
	got := f.send(q, "jobs")
	jobs, ok := got["jobs"].([]proto.ActiveJob)
	fields := 4
	if q.Op == "assistant-pc" {
		fields += 2
		var lines []string
		rendered, _ := got["stdout"].(string)
		observed := strings.Split(rendered, "\n")
		for i, j := range jobs {
			line := j.ID + "  " + j.Task + "  " + pcExecState(j.State)
			switch {
			case j.Task == "自检" && j.State == "done":
				line += "  离线任务目录读写校验通过"
			case j.State == "done" && (j.Task == "文件校验" || j.Task == "ZIP打包" || j.Task == "ZIP解包"):
				line += "  " + j.Task + "完成"
			case (j.State == "running" || j.State == "cancelling") && i < len(observed) && strings.HasSuffix(observed[i], "  处理中"):
				// A worker can be waiting for the file lane or already processing.
				line += "  处理中"
			}
			lines = append(lines, line)
		}
		if len(lines) == 0 {
			lines = []string{"还没有任务"}
		}
		if got["stdout"] != strings.Join(lines, "\n") || got["exit_code"] != 0 {
			f.t.Fatal("terminal differs from authorized list", got)
		}
	}
	if !ok || jobs == nil || len(got) != fields || got["work"] != "ws01" || got["slot"] != slot || len(jobs) != len(ids) {
		f.t.Fatalf("expected station %d jobs %v, got %v", slot, ids, got)
	}
	var found []string
	for _, job := range jobs {
		if !validSlotJob(job.ID, job.Task, job.State) || !slices.Contains(ids, job.ID) || slices.Contains(found, job.ID) {
			f.t.Fatal("unexpected or duplicate job", job)
		}
		found = append(found, job.ID)
	}
	if n != len(f.z.history.Events) || stations != len(f.z.slots) {
		f.t.Fatal("read wrote history or started a station")
	}
}

func TestAssistantJobsOnlyCurrentTurn(t *testing.T) {
	f := collectionStart(t, false)
	start := func(q zoneInput) row {
		t.Helper()
		id := f.send(q, "forward")["id"].(string)
		return f.send(assistCommand(id, ""), "assistant")
	}
	a := start(assistMessage("one", "@claude 查任务"))
	b := start(inflightGroupInput())
	qa, qb := pcObservation(a, "jobs"), pcObservation(b, "jobs")
	expectAssistantJobs(f, qa, 1)
	first := f.send(pcObservation(a, "run", "自检", "--bg"), "submitted")["job"].(string)
	expectAssistantJobs(f, qb, 1)
	second := f.send(pcObservation(b, "run", "自检", "--bg"), "submitted")["job"].(string)
	if first == second {
		t.Fatal("fixture did not create distinct jobs")
	}
	expectAssistantJobs(f, qa, 1, first)
	expectAssistantJobs(f, qb, 1, second)
	expectAssistantJobs(f, zoneInput{Op: "jobs"}, 1, first, second)
	f.reject(pcObservation(a, "wait", second))
	f.reject(pcObservation(b, "cancel", first))

	// Reading a list cannot consume a task or cancel a later wait.
	f.send(pcObservation(a, "cancel", first), "cancel")
	expectAssistantJobs(f, qa, 1, first)
	wait := pcObservation(a, "wait", first)
	got, err := f.z.event(t.Context(), wait)
	if err != nil || got["job"] != first || got["action"] != "completed" && got["action"] != "cancelled" {
		t.Fatal(got, err)
	}
	f.reject(wait)
	expectAssistantJobs(f, qa, 1, first)
	expectAssistantJobs(f, qb, 1, second)
	f.send(pcObservation(b, "wait", second), "completed")
	f.send(zoneInput{Op: "assistant", ID: qa.ID, Assistant: &assistantInput{UseResult: true}}, "assistant")
	f.reject(qa)

	// A later request may reuse the same terminal. Neither old record
	// belongs to the new turn, even though both are still on this station.
	next := start(assistMessage("two", "@claude 再查一次"))
	if next["handle"] != a["handle"] {
		t.Fatal("expected terminal reuse", next)
	}
	expectAssistantJobs(f, pcObservation(next, "jobs"), 1)
	expectAssistantJobs(f, zoneInput{Op: "jobs"}, 1, first, second)
	f.reject(qa)
}

func TestAssistantJobsSelectedStation(t *testing.T) {
	f := collectionStart(t, false)
	f.send(collectionMsg("stations"), "forward")
	sent := tickSent(f)
	current := pcObservation(sent, "jobs")
	second := pcObservation(sent, "--站", "2", "jobs")
	f.reject(second)
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	f.reject(pcObservation(sent, "--站", "3", "jobs"))
	expectAssistantJobs(f, second, 2)
	job := f.send(pcObservation(sent, "--站", "2", "run", "自检", "--bg"), "submitted")["job"].(string)
	expectAssistantJobs(f, second, 2, job)
	expectAssistantJobs(f, current, 1)
	f.send(zoneInput{Op: "select", Slot: 2}, "selected")
	expectAssistantJobs(f, current, 2, job)
	expectAssistantJobs(f, pcObservation(sent, "--站", "1", "jobs"), 1)
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	f.reject(current)
	f.reject(second)
	f.send(zoneInput{Op: "link"}, "linked")
	expectAssistantJobs(f, current, 2, job)
	f.send(pcObservation(sent, "wait", job), "completed")
	f.restart()
	expectAssistantJobs(f, current, 2)
	if len(f.z.slots) != 0 {
		t.Fatal("history recreated a station")
	}
}

func TestAssistantJobsImportedFilePermissions(t *testing.T) {
	f := collectionStart(t, false)
	f.send(inboundMsg("doc", "样本.txt", "合成文本", 0), "buffer")
	f.send(dispatchMsg("caption", "@codex 查看附件"), "buffer")
	if batch := f.inFlush(4); len(batch) != 1 || batch[0]["uploaded"] != 1 {
		t.Fatal(batch)
	}
	old := tickSent(f)
	tree, err := f.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	g := nativeStoreFlow(t, nativeFresh(t, tree))
	sent := g.send(zoneInput{Op: "assistant-status", Mode: "collect"}, "assistant-status")["items"].([]row)[0]
	q := pcObservation(sent, "jobs")
	if q.PC.Origin == "" {
		t.Fatal("missing import identity")
	}
	g.reject(pcObservation(old, "jobs"))
	job := g.send(pcObservation(sent, "run", "ZIP打包", nativeInput+"样本.txt", "--bg"), "submitted")["job"].(string)
	expectAssistantJobs(g, q, 1, job)
	g.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	g.reject(q)
	expectAssistantJobs(g, zoneInput{Op: "jobs"}, 1)
	g.send(zoneInput{Op: "file-link"}, "file-link")
	expectAssistantJobs(g, q, 1, job)
	g.send(pcObservation(sent, "wait", job), "completed")
}

func TestAssistantJobsRejectMalformed(t *testing.T) {
	f := collectionStart(t, false)
	f.send(collectionMsg("bad"), "forward")
	sent := tickSent(f)
	next := f.send(collectionMsg("later"), "forward")["id"].(string)
	n := len(f.z.history.Events)
	for _, argv := range [][]string{
		nil, {"jobs", "extra"}, {"jobs", "--bg"}, {"jobs", "--站", "1"}, {"--站", "1"},
		{"--站", "01", "jobs"}, {"--站", "1", "jobs", "--"}, {"--站", "2", "--站", "1", "jobs"},
		{"run"}, {"--站", "1", "run"}, {"wait"}, {"cancel"},
	} {
		f.reject(pcObservation(sent, argv...))
	}
	for _, alter := range []func(*zoneInput){
		func(q *zoneInput) { q.ID = next },
		func(q *zoneInput) { q.PC.Handle = "term_unrelated" },
		func(q *zoneInput) { q.PC.Thread = "ext-claude" },
		func(q *zoneInput) { q.PC.Origin = "unrelated" },
		func(q *zoneInput) { q.Slot = 1 },
		func(q *zoneInput) { q.Op = "jobs" },
	} {
		q := pcObservation(sent, "jobs")
		alter(&q)
		f.reject(q)
	}
	if n != len(f.z.history.Events) || len(f.z.slots) != 0 {
		t.Fatal("rejected lookup had effects")
	}
	expectAssistantJobs(f, pcObservation(sent, "jobs"), 1)
}

func TestAssistantJobsAfterWorkspaceRestart(t *testing.T) {
	p := newTestSupervisor(t, false)
	id := supervisedStep(t, p, collectionMsg("restart"), "forward")["id"].(string)
	sent := supervisedStep(t, p, assistCommand(id, ""), "assistant")
	job := supervisedStep(t, p, pcObservation(sent, "run", "自检", "--bg"), "submitted")["job"].(string)
	if len(p.stations) != 1 {
		t.Fatal("missing station")
	}
	for _, owner := range p.stations {
		awaitCancelState(t, owner.slot, job, "done")
	}
	read := func() {
		t.Helper()
		before := p.committed
		out := supervisedStep(t, p, pcObservation(sent, "jobs"), "jobs")
		items, ok := out["jobs"].([]any)
		if !ok || len(items) != 1 || items[0].(map[string]any)["id"] != job || len(items[0].(map[string]any)) != 3 ||
			out["stdout"] != job+"  自检  已完成  离线任务目录读写校验通过" || before != p.committed {
			t.Fatal("lost live task or changed history", out)
		}
	}
	read()
	supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
	read()
	wait := pcObservation(sent, "wait", job)
	supervisedStep(t, p, wait, "completed")
	supervisedStep(t, p, wait, "error")
}

func TestAssistantJobsColdStartRetiresLostReceipt(t *testing.T) {
	f := newInflightFixture(t)
	f.send(collectionMsg("old"), "forward")
	sent := tickSent(f.collectionFlow)
	q := pcObservation(sent, "jobs")
	job := f.send(pcObservation(sent, "run", "自检", "--bg"), "submitted")["job"].(string)
	expectAssistantJobs(f.collectionFlow, q, 1, job)
	// The station itself is gone. A lookup must neither re-create it nor
	// make an already retired receipt available to a subsequent request.
	n := len(f.z.history.Events)
	f.reopen(true)
	for range 2 {
		f.reject(q)
		f.reject(pcObservation(sent, "wait", job))
		expectAssistantJobs(f.collectionFlow, zoneInput{Op: "jobs"}, 1)
		if len(f.z.slots) != 0 || len(f.z.history.Events) != n+1 || f.z.history.Events[n].Request.Op != "lost-jobs" {
			t.Fatal("cold restart recreated a station or repeated a retirement")
		}
		f.reopen(false)
	}
}
