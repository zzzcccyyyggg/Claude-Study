package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/station"
)

// Observe completion without collecting results. Poll jobs only if the
// asynchronous worker hasn't yet reached its terminal state.
func awaitCancelState(t *testing.T, s *localSlot, id, want string) {
	t.Helper()
	end := time.Now().Add(15 * time.Second)
	for {
		list, err := s.list(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, j := range list {
			if j.ID == id && !slotJobPending(j.State) {
				if j.State != want {
					t.Fatalf("expected %s, got %#v", want, j)
				}
				return
			}
		}
		if time.Now().After(end) {
			t.Fatalf("job %s pending: %v", id, list)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func cancelFinished(f *collectionFlow, sent row, id, state string) row {
	f.t.Helper()
	turn := f.z.turns[sent["id"].(string)]
	awaitCancelState(f.t, f.z.slots[turn.stationSlot], id, state)
	out := f.send(pcObservation(sent, "cancel", id), "cancel")
	if out["state"] != state || out["exit_code"] != 0 || !slices.Equal(out["requests"].([]string), []string{"cancel"}) ||
		turn.job == nil || turn.output != nil || turn.stationAnswer != "" || turn.deferred != nil {
		f.t.Fatal("cancel collected a result or changed the pending turn", out)
	}
	rec := f.z.history.Events[len(f.z.history.Events)-1]
	if rec.Request.Op != "cancel" || rec.Outcome.Job.Cancel == nil || !rec.validOutcome() || sensitiveRecord(rec) {
		f.t.Fatal("invalid cancellation receipt")
	}
	return out
}

func TestPCCancelRelay(t *testing.T) {
	raw := []byte("receipt only")
	s, ctx, q := deferredWorkerSlot(t, raw)
	awaitCancelState(t, s, q.Job, "done")
	key := stationAddress{Comm: "ws01", Work: "ws02", Slot: 2, Allocation: 1}
	w := &deferredWorkerWire{ctx: ctx, p: &zoneSupervisor{stations: map[stationAddress]*ownedStation{key: {slot: s}}}}
	pipe := &workspacePipe{in: bufio.NewScanner(&w.replies), out: json.NewEncoder(w)}
	proxy := &localSlot{proxy: &slotProxy{pipe: pipe, address: key}}
	job, err := proxy.cancel(ctx, q.Job)
	out := row{}
	if err != nil || !job.cancelOutput(out) || out["path"] != q.Path || out["size"].(int64) <= 0 ||
		len(w.calls) != 1 || w.calls[0].Op != "cancel" || w.calls[0].ID != q.Job || w.calls[0].Address != key {
		t.Fatal(err, w.calls, job, out)
	}
	last := proxy.lastStatus().LastXfer
	if _, ok := s.checks[q.Job]; !ok || last == nil || last.Kind != "put" {
		t.Fatal("cancel consumed the wait or downloaded an output")
	}
	if _, err := proxy.readPCFolder(ctx, q); err == nil {
		t.Fatal("cancel granted a file before wait")
	}
	got := deferredWorkerWait(t, ctx, proxy, q)
	if got.Deferred.Bytes != out["size"] {
		t.Fatal(out, got)
	}
	reply, err := proxy.readPCFolder(ctx, q)
	if err != nil || reply == nil || reply.Member == nil || reply.Member.File == nil {
		t.Fatal(reply, err)
	}
	checkPackedResult(t, reply.Member.File.Data, raw)
}

func TestPCCancelAccessAndReplay(t *testing.T) {
	f := deferredFlow(t)
	sent := assistantFolderTurn(f, "codex", "a.txt", "content")
	id := f.send(pcObservation(sent, "--站", "2", "run", "ZIP打包", nativeInput+"a.txt", "--bg"), "submitted")["job"].(string)
	q := pcObservation(sent, "cancel", id)
	q.PC.Handle = "term_foreign"
	f.reject(q)
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(pcObservation(sent, "cancel", id))
	f.reject(zoneInput{Op: "cancel", ID: id})
	f.send(zoneInput{Op: "file-link"}, "file-link")
	out := cancelFinished(f, sent, id, "done")
	n := len(f.z.history.Events) - 1
	source := "成果/packed-" + id + ".zip"
	if out["slot"] != 2 || out["path"] != source {
		t.Fatal(out)
	}
	f.reject(pcObservation(sent, "--站", "2", "get", source, pcOutDir))
	f.reject(zoneInput{Op: "assistant", ID: sent["id"].(string), Assistant: &assistantInput{UseResult: true}})
	got := f.send(pcObservation(sent, "wait", id), "completed")
	if !slices.Equal(got["requests"].([]string), []string{"wait", "get"}) || got["stdout"] != out["stdout"] {
		t.Fatal(got)
	}
	f.reject(pcObservation(sent, "wait", id))
	f.reject(pcObservation(sent, "cancel", id))
	f.restart()
	if len(f.z.slots) != 0 || f.z.turns[sent["id"].(string)].stationAnswer != got["result"] {
		t.Fatal("replay reran a job")
	}

	// An older session recorded only the status. Preserve that row hash
	// when a new wait is appended to the v30 history.
	h := f.z.history
	for i := 0; i <= n; i++ {
		h.Events[i].Revision = 30
	}
	r := &h.Events[n]
	if r.validOutcome() {
		t.Fatal("v30 accepted a v31 observation")
	}
	r.Outcome.Job.Cancel = nil
	delete(out, "path")
	delete(out, "size")
	out["stdout"] = id + "  ZIP打包  已完成"
	r.Result = rowHash(out)
	f.restart()
	if len(f.z.slots) != 0 || f.z.turns[sent["id"].(string)].stationAnswer != got["result"] {
		t.Fatal("mixed replay lost output")
	}
}

func TestPCCancelDirectJob(t *testing.T) {
	f := collectionStart(t, false)
	id, job := newJobRequest(f, false)
	awaitCancelState(t, f.z.slots[f.z.turns[id].stationSlot], job, "done")
	cancel := zoneInput{Op: "cancel", ID: job}
	for range 2 {
		ack := f.send(cancel, "cancel")
		if ack["stdout"] != job+"  自检  已完成  离线任务目录读写校验通过" || f.z.turns[id].job == nil {
			t.Fatal(ack)
		}
	}
	f.send(zoneInput{Op: "wait", ID: job}, "completed")
	f.reject(cancel)
	f.restart()
	f.reject(cancel)
	if f.z.hasPendingJob() || len(f.z.slots) != 0 {
		t.Fatal("a cancellation recreated a completed job")
	}
}

func TestPCCancelInvalidReceipt(t *testing.T) {
	fixture := func() zoneRecord {
		j := labTask{ID: "x", Task: "ZIP打包", State: "done", Trace: []string{"cancel"}}
		j.Cancel = &cancelReceipt{tableReceipt: tableReceipt{Progress: []tableProgress{{State: "done"}},
			Output: &station.OutputFile{Path: "成果/packed-x.zip", Bytes: 194}}}
		return zoneRecord{Revision: 31, Request: zoneInput{Op: "cancel", ID: "x"}, Outcome: &recordedJob{Job: j, CancelLine: true}}
	}
	if !fixture().validOutcome() {
		t.Fatal("valid receipt refused")
	}
	for name, change := range map[string]func(*labTask){
		"absent":         func(j *labTask) { j.Cancel = nil },
		"missing output": func(j *labTask) { j.Cancel.Output = nil },
		"another job":    func(j *labTask) { j.Cancel.Output.Path = "成果/packed-other-x.zip" },
		"wrong result":   func(j *labTask) { j.Cancel.Video = &station.VideoInfo{} },
		"unsupported":    func(j *labTask) { j.Task = "受控程序" },
		"size":           func(j *labTask) { j.Cancel.Output.Bytes = 4 << 30 },
		"step":           func(j *labTask) { j.Cancel.Progress[0].Step = "伪造\n进度" },
		"message":        func(j *labTask) { j.Cancel.Progress[0].Message = strings.Repeat("a", 301) },
		"mixed states":   func(j *labTask) { j.State = "running" },
		"early result":   func(j *labTask) { j.State, j.Cancel.Progress[0].State = "running", "running" },
		"collection":     func(j *labTask) { j.Trace = []string{"cancel", "get"} },
		"body":           func(j *labTask) { j.File = &labFile{Name: "bad.txt"} },
		"pending get":    func(j *labTask) { j.Deferred = j.Cancel.Output },
	} {
		r := fixture()
		change(&r.Outcome.Job)
		if r.validOutcome() || r.Outcome.Job.cancelOutput(row{}) {
			t.Fatalf("accepted %s", name)
		}
	}
	r := fixture()
	r.Request.Op, r.Outcome.CancelLine = "wait", false
	if r.validOutcome() {
		t.Fatal("wait accepted cancel metadata")
	}
	info := station.JobInfo{Task: "文件校验", State: "done", TaskResult: station.TaskResult{
		Checksum: &station.ArchiveDigest{SHA256: digestFile([]byte("a")), Bytes: 1}}}
	if cancelObservation(info, slotJobCheck{task: info.Task, digest: digestFile([]byte("b")), size: 1}) != nil {
		t.Fatal("unrelated checksum accepted")
	}
}

func TestPCCancelTerminal(t *testing.T) {
	type example struct {
		task, want string
		result     station.TaskResult
	}
	cases := []example{
		{"自检", "", station.TaskResult{}},
		{"工具自检", "", station.TaskResult{}},
		{"视频信息", "\n时长：01:02:03.004\n分辨率：320 × 200\n视频编码：h264", station.TaskResult{Video: &station.VideoInfo{DurationMS: 3723004, Width: 320, Height: 200, Codec: "h264"}}},
		{"视频抽帧", "\n图片：成果/frame-x.png\n分辨率：640 × 480", station.TaskResult{Frame: &station.VideoFrame{Path: "成果/frame-x.png", Width: 640, Height: 480}}},
		{"响度统一", "\n成果：成果/loudness-x.m4a\n大小：32 B\n整段响度：-14.00 → -16.00 LUFS\n真峰值：-3.50 → -2.00 dBTP", station.TaskResult{Output: &station.OutputFile{Path: "成果/loudness-x.m4a", Bytes: 32}, Loudness: &station.LoudnessResult{InputLUFS: -14, OutputLUFS: -16, InputDBTP: -3.5, OutputDBTP: -2}}},
		{"图片裁剪", "\n图片：成果/image-x.png\n大小：32 B", station.TaskResult{Output: &station.OutputFile{Path: "成果/image-x.png", Bytes: 32}}},
		{"图片改尺寸", "\n图片：成果/image-x.jpg\n大小：32 B", station.TaskResult{Output: &station.OutputFile{Path: "成果/image-x.jpg", Bytes: 32}}},
		{"图片转格式", "\n图片：成果/image-x.png\n大小：32 B", station.TaskResult{Output: &station.OutputFile{Path: "成果/image-x.png", Bytes: 32}}},
	}
	for task, output := range nativeFixedOutput {
		if archiveTask(task) || tableTask(task) || task == "视频抽帧" {
			continue
		}
		name, ext, _ := strings.Cut(output, ".")
		filename := "成果/" + name + "-x." + ext
		cases = append(cases, example{task, fmt.Sprintf("\n%s：%s\n大小：32 B", outputLabel(task), filename), station.TaskResult{Output: &station.OutputFile{Path: filename, Bytes: 32}}})
	}
	for _, c := range cases {
		j := labTask{ID: "x", Task: c.task, State: "done", Trace: []string{"cancel"}}
		j.Cancel = cancelObservation(station.JobInfo{ID: j.ID, Task: j.Task, State: j.State, TaskResult: c.result}, slotJobCheck{task: j.Task})
		out := row{}
		if !j.cancelOutput(out) || out["stdout"] != "x  "+j.Task+"  已完成"+c.want || out["exit_code"] != 0 {
			t.Fatal(j, out)
		}
	}
	for _, state := range []string{"queued", "running", "cancelling", "cancelled", "failed"} {
		info := station.JobInfo{ID: "x", Task: "ZIP打包", State: state, Step: "\n" + strings.Repeat("测", 120), Message: "\u202e" + strings.Repeat("值", 300)}
		j := labTask{ID: "x", Task: info.Task, State: info.State, Trace: []string{"cancel"}, Cancel: cancelObservation(info, slotJobCheck{task: info.Task})}
		out := row{}
		if !j.cancelOutput(out) || out["stdout"] != "x  ZIP打包  "+pcExecState(state)+"  ?"+strings.Repeat("测", 119)+"  ?"+strings.Repeat("值", 299) || out["exit_code"] != 0 {
			t.Fatal(out)
		}
	}
}
