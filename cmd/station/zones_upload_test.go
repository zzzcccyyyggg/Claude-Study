package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

func uploadTurn(f *collectionFlow, via bool, sizes ...int) zoneInput {
	f.t.Helper()
	for i, size := range sizes {
		q := dispatchMsg(fmt.Sprintf("doc-%d", i), "")
		q.Message.Attachment = &wxbridge.Attachment{Name: fmt.Sprintf("样本%d.txt", i), Data: bytes.Repeat([]byte{byte('a' + i)}, size)}
		f.send(q, "buffer")
	}
	f.send(dispatchMsg("caption", "@codex 请处理附件"), "buffer")
	in := f.inFlush(4)
	if len(in) != 1 || in[0]["uploaded"] != len(sizes) {
		f.t.Fatal(in)
	}
	q := zoneInput{Op: "act", ID: in[0]["id"].(string), Task: "文件校验", Mode: "interrupt-upload"}
	if len(sizes) > 1 {
		q.Task = "ZIP打包"
	}
	if via {
		q.Op = "compute"
		f.send(assistCommand(q.ID, ""), "assistant")
	}
	return q
}

func uploadProgress(t *testing.T, r row, file, reused, saved int, n int64) uploadReceipt {
	t.Helper()
	got, ok := r["upload"].(uploadReceipt)
	if !ok || got.File != file || got.SavedBytes != n || got.ReusedBlocks != reused || got.SavedBlocks != saved || (r["action"] == "interrupted") != got.Interrupted {
		t.Fatalf("upload receipt %+v for %s", got, r["action"])
	}
	tr := r["requests"].([]string)
	if !slices.Equal(tr, r["trace"].([]string)) || got.Interrupted && (slices.Contains(tr, "run") || r["job"] != nil) {
		t.Fatal(r)
	}
	return got
}

func TestUploadThreePartsAndOneRun(t *testing.T) {
	f := collectionStart(t, false)
	f.z.history = nil
	q := uploadTurn(f, true, 17<<20)
	var batch uint64
	for i, n := range []int64{8 << 20, 16 << 20, 17 << 20} {
		r := f.send(q, "interrupted")
		uploadProgress(t, r, 1, i, i+1, n)
		if strings.Join(r["requests"].([]string), " ") != "put "+strings.Repeat("xfer.pc ", 3-i)+"chunk" {
			t.Fatal(r)
		}
		p := f.z.turns[q.ID].upload
		if i == 0 {
			batch = p.batch
		}
		if p.batch != batch || p.owner != f.z.slots[1] {
			t.Fatal("batch changed")
		}
		if jobs := f.send(zoneInput{Op: "jobs"}, "jobs")["jobs"].([]proto.ActiveJob); len(jobs) != 0 {
			t.Fatal(jobs)
		}
		f.reject(assistCommand(q.ID, "不能提前完成"))
		f.reject(zoneInput{Op: "wait", ID: q.ID})
	}
	q.Mode = "background"
	done := f.send(q, "submitted")
	uploadProgress(t, done, 1, 3, 3, 17<<20)
	if !slices.Equal(done["requests"].([]string), []string{"put", "xfer.pc", "commit", "run"}) {
		t.Fatal(done)
	}
	f.reject(q)
	job := done["job"].(string)
	f.send(zoneInput{Op: "wait", ID: job}, "completed")
	if jobs := f.send(zoneInput{Op: "jobs"}, "jobs")["jobs"].([]proto.ActiveJob); len(jobs) != 1 || jobs[0].ID != job {
		t.Fatal(jobs)
	}
	f.reject(zoneInput{Op: "wait", ID: job})
	f.reject(q)
}

func TestUploadResumeGuards(t *testing.T) {
	for _, via := range []bool{false, true} {
		f := collectionStart(t, false)
		q := uploadTurn(f, via, 650<<10)
		q.Params = []string{digestFile(f.z.turns[q.ID].inputs[0].Data)}
		uploadProgress(t, f.send(q, "interrupted"), 1, 0, 1, 650<<10)
		s := f.z.slots[1]
		seq := s.seq
		q.Mode = ""
		bad := q
		bad.Mode = "other"
		f.reject(bad)
		bad = q
		bad.Task = "ZIP打包"
		bad.Params = nil
		f.reject(bad)
		bad = q
		bad.Params = nil
		f.reject(bad)
		bad = q
		bad.Slot = 2
		f.reject(bad)
		bad = q
		bad.Op = "compute"
		if via {
			bad.Op = "act"
		}
		f.reject(bad)
		f.reject(assistCommand(q.ID, "不要消费"))
		if len(f.send(zoneInput{Op: "assistant", Assistant: &assistantInput{}}, "assistant")["items"].([]row)) != 0 {
			t.Fatal("dispatched again")
		}
		f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
		f.reject(q)
		f.send(zoneInput{Op: "file-link"}, "file-link")
		file := f.z.turns[q.ID].inputs[0]
		file.Data[0] ^= 1
		f.reject(q)
		file.Data[0] ^= 1
		if s.seq != seq {
			t.Fatal("unauthorized retry reached station")
		}
		r := f.send(q, "completed")
		uploadProgress(t, r, 1, 1, 1, 650<<10)
		if !slices.Contains(r["requests"].([]string), "run") || slices.Contains(r["requests"].([]string), "chunk") {
			t.Fatal(r)
		}
		f.reject(q)
		f.restart()
		if len(f.z.slots) != 0 || f.z.jobsLost || f.z.turns[q.ID].upload != nil {
			t.Fatal("replayed an upload")
		}
		f.reject(q)
	}
}

func TestUploadCommittedPrefix(t *testing.T) {
	f := collectionStart(t, false)
	sizes := []int{12, 320 << 10, 335 << 10, 24}
	q := uploadTurn(f, false, sizes...)
	a := f.send(q, "interrupted")
	uploadProgress(t, a, 2, 0, 1, int64(sizes[1]))
	if strings.Join(a["requests"].([]string), " ") != "put put xfer.pc chunk" {
		t.Fatal(a)
	}
	b := f.send(q, "interrupted")
	uploadProgress(t, b, 3, 0, 1, int64(sizes[2]))
	if strings.Join(b["requests"].([]string), " ") != "put xfer.pc commit put xfer.pc chunk" {
		t.Fatal(b)
	}
	q.Mode = ""
	c := f.send(q, "completed")
	uploadProgress(t, c, 3, 1, 1, int64(sizes[2]))
	if !strings.HasPrefix(strings.Join(c["requests"].([]string), " "), "put xfer.pc commit put run") {
		t.Fatal(c)
	}
	entry := f.z.turns[q.ID]
	if entry.output == nil {
		t.Fatal("missing ZIP")
	}
	raw, err := entry.channel.client.Get(t.Context(), entry.output.Name)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(z.File) != len(sizes) {
		t.Fatal(err)
	}
	for i, file := range z.File {
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil || !bytes.Equal(b, bytes.Repeat([]byte{byte('a' + i)}, sizes[i])) {
			t.Fatal("wrong file", file.Name)
		}
	}
}

func TestUploadRestartRequiresFreshRegistration(t *testing.T) {
	for _, via := range []bool{false, true} {
		f := collectionStart(t, false)
		q := uploadTurn(f, via, 360<<10)
		uploadProgress(t, f.send(q, "interrupted"), 1, 0, 1, 360<<10)
		status := zoneInput{Op: "assistant-status"}
		get := func(f *collectionFlow, live bool) {
			r := f.send(status, "assistant-status")["items"].([]row)[0]
			if r["id"] != q.ID || r["next"] != "resume-upload" || r["station_retained"] != live {
				t.Fatal(r)
			}
		}
		get(f, true)
		if _, err := f.z.nativeSnapshot(); err == nil {
			t.Fatal("cold export lost the pending binding")
		}
		f = hostCycle(t, f, true)
		get(f, false)
		if len(f.z.slots) != 0 {
			t.Fatal("restored a live station")
		}
		q.Mode = "background"
		r := f.send(q, "submitted")
		obs := uploadProgress(t, r, 1, 0, 1, 360<<10)
		if !obs.Restarted || strings.Join(r["requests"].([]string), " ") != "put xfer.pc chunk commit run" {
			t.Fatal(r)
		}
		f.send(zoneInput{Op: "wait", ID: r["job"].(string)}, "completed")
		f.restart()
		f.reject(q)
	}
}

func TestUploadInvalidBeforeAnyIO(t *testing.T) {
	f := collectionStart(t, false)
	q := uploadTurn(f, false, station.InlineBytes)
	f.reject(q)
	if len(f.z.slots) != 0 || !f.z.queue.Ready(q.ID) {
		t.Fatal("changed state on invalid interrupt")
	}
	f = collectionStart(t, false)
	q = uploadTurn(f, false, station.InlineBytes+1)
	q.Task = "invalid"
	f.reject(q)
	q.Task = "文件校验"
	q.Params = []string{"invalid"}
	f.reject(q)
	if len(f.z.slots) != 0 || !f.z.queue.Ready(q.ID) {
		t.Fatal("invalid command claimed the turn")
	}
}

func TestUploadRemovedStation(t *testing.T) {
	f := collectionStart(t, false)
	q := uploadTurn(f, true, 350<<10)
	f.send(q, "interrupted")
	mode, all, err := f.z.manager.StationInventory("ws01")
	if err != nil || len(all) != 2 {
		t.Fatal(err)
	}
	away := []workspace.Station{all[1]}
	f.send(zoneInput{Op: "stations", ID: "ws01", Mode: mode, Stations: &away}, "stations")
	f.send(zoneInput{Op: "stations", ID: "ws01", Mode: mode, Stations: &all}, "stations")
	q.Slot = 1
	q.Mode = "background"
	f.reject(q)
	f.restart()
	f.reject(q)
}

func TestUploadHistoryBudget(t *testing.T) {
	for _, via := range []bool{true, false} {
		f := collectionStart(t, false)
		q := uploadTurn(f, via, 350<<10)
		count := 5
		if via {
			count++
		}
		h := f.z.history
		used := h.Events
		h.Events = make([]zoneRecord, historyCount-count)
		f.reject(q)
		if len(f.z.slots) != 0 {
			t.Fatal("accepted a transfer without room for its retry")
		}
		h.Events = used
		f.send(q, "interrupted")
		step := zoneInput{Op: "advance", Seconds: 1}
		for len(h.Events) < historyCount-count {
			f.send(step, "flushed")
		}
		f.reject(step)
		q.Mode = "background"
		job := f.send(q, "submitted")["job"].(string)
		f.send(zoneInput{Op: "wait", ID: job}, "completed")
		if via {
			f.send(zoneInput{Op: "assistant", ID: q.ID, Assistant: &assistantInput{UseResult: true}}, "assistant")
		}
		out := f.send(zoneInput{Op: "peek"}, "outbox")
		f.send(zoneInput{Op: "ack", ID: out["id"].(string)}, "ack")
		if h.full || len(f.z.queue.Pending()) != 0 {
			t.Fatal("no room to finish")
		}
		f.restart()
	}
}

func TestUploadRejectCorruptedReceipt(t *testing.T) {
	f := collectionStart(t, false)
	q := uploadTurn(f, true, 320<<10)
	f.send(q, "interrupted")
	h := f.z.history
	rec := h.Events[len(h.Events)-1]
	for _, trace := range [][]string{nil, {"put", "xfer.pc", "chunk", "run"}, {"put", "commit"}, {"put", "wait"}} {
		if preRunTrace(trace) {
			t.Fatal(trace)
		}
	}
	j := rec.Outcome.Job
	for _, bad := range []uploadReceipt{{File: 0}, {File: 1, SavedBytes: 3, SavedBlocks: 1}, {File: 1, SavedBlocks: 1, ReusedBlocks: 2, SavedBytes: 320 << 10}} {
		if bad.valid(f.z.turns[q.ID].inputs) {
			t.Fatal(bad)
		}
	}
	rec.Outcome.Job.Upload.SavedBytes--
	snapshot, e := h.checkpoint()
	if e != nil {
		t.Fatal(e)
	}
	if z, e := restoreZones(t.Context(), snapshot["snapshot"].([]byte)); e == nil {
		z.close()
		t.Fatal("bad observation restored", j.Upload)
	}
}
