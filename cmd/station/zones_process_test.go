package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

func TestStationWorkerChild(t *testing.T) {
	if os.Getenv("WSCOMPUTE_TEST_WORKER") != "child" {
		return
	}
	if stationWorker("") != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func newTestProcess(t *testing.T, dir string) *localSlot {
	t.Helper()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(exe, "-test.run=^TestStationWorkerChild$")
	cmd.Env = append(os.Environ(), "WSCOMPUTE_TEST_WORKER=child", "TMPDIR="+dir, "TEMP="+dir, "TMP="+dir)
	s, e := startStationProcess(cmd)
	if e != nil {
		t.Fatal(e)
	}
	return s
}

func TestStationProcessReceipts(t *testing.T) {
	dir := t.TempDir()
	f := collectionStart(t, false)
	s := newTestProcess(t, dir)
	f.z.slots[1] = s
	if s.worker == nil || s.worker.Pid == os.Getpid() {
		t.Fatal("expected a separate worker")
	}
	id, job := newJobRequest(f, true)
	q := zoneInput{Op: "runtime-status"}
	before := len(f.z.history.Events)
	status := f.send(q, "runtime-status")
	rows := status["stations"].([]row)
	if len(rows) != 1 || rows[0]["connected"] != true || rows[0]["process"] != true || rows[0]["outstanding"] != true || len(f.z.history.Events) != before {
		t.Fatal(status)
	}
	f.reject(zoneInput{Op: "runtime-status", Slot: 1})
	if e := s.worker.Kill(); e != nil {
		t.Fatal(e)
	}
	until := time.Now().Add(10 * time.Second)
	for !s.disconnected() && time.Now().Before(until) {
		time.Sleep(10 * time.Millisecond)
	}
	if !s.disconnected() {
		t.Fatal("child did not disconnect")
	}
	f.reject(zoneInput{Op: "cancel", ID: job})
	if lost := f.send(zoneInput{Op: "wait", ID: job}, "lost"); lost["state"] != "unknown" || lost["id"] != id {
		t.Fatal(lost)
	}
	f.reject(zoneInput{Op: "wait", ID: job})
	notice := f.send(zoneInput{Op: "peek"}, "outbox")
	if !strings.Contains(strings.Join(notice["parts"].([]string), ""), "结果未知") {
		t.Fatal(notice)
	}
	f.confirm(notice)
	turn := f.send(restartMessage("new", "请重新检查"), "forward")
	f.send(zoneInput{Op: "act", ID: turn["id"].(string), Task: "自检"}, "completed")
	if f.z.slots[1] == s {
		t.Fatal("task sent to the dead worker")
	}
	f.restart()
	if len(f.z.slots) != 0 || f.z.jobsLost {
		t.Fatal("replayed process-backed job")
	}
	f.reject(zoneInput{Op: "wait", ID: job})
}

func TestStationProcessTeardown(t *testing.T) {
	dir := t.TempDir()
	a, b := newTestProcess(t, dir), newTestProcess(t, dir)
	defer b.close()
	if a.worker.Pid == b.worker.Pid {
		a.close()
		t.Fatal("same worker")
	}
	_, err := a.run(t.Context(), "ZIP打包", []labFile{{Name: "示例.txt", Data: []byte("local")}})
	a.close()
	if err != nil {
		t.Fatal(err)
	}
	result, err := b.run(t.Context(), "自检", nil)
	if err != nil || result.State != "done" {
		t.Fatal(result, err)
	}
	paths, err := filepath.Glob(filepath.Join(dir, "zones-slot-*"))
	if err != nil || len(paths) != 1 {
		t.Fatal("retired worker left files behind", paths, err)
	}
}

func TestZoneDiskTransferRestore(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, dir)
	}
	f := collectionStart(t, false)
	f.z.processes = true
	q := zoneInput{Op: "runtime-status"}
	count := func() int {
		items, e := filepath.Glob(filepath.Join(dir, "wscompute-xfer-*"))
		if e != nil {
			t.Fatal(e)
		}
		return len(items)
	}
	raw := []byte("held across restart")
	file := zoneInput{Op: "message", Message: &wxbridge.Event{ID: "doc1", Side: "L", Title: "主控", Attachment: &wxbridge.Attachment{Name: "文件.txt", Data: raw}}}

	f.send(file, "buffer")
	if count() != 1 {
		t.Fatal("inbox is not backed by a directory")
	}
	status := f.send(q, "runtime-status")
	if info := status["files"].(row); info["disk"] != true || info["in"] != 1 || info["bytes"] != int64(len(raw)) {
		t.Fatal(status)
	}
	data := f.send(zoneInput{Op: "checkpoint"}, "checkpoint")["snapshot"].([]byte)
	f.z.close()
	if count() != 0 {
		t.Fatal("old inbox survived close")
	}
	ctx := context.WithValue(t.Context(), stationProcesses{}, true)
	var e error
	f.z, e = restoreZones(ctx, data)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(f.z.close)
	got, err := f.z.inbox.Input("文件.txt")
	if err != nil || !bytes.Equal(got, raw) || count() != 1 {
		t.Fatal("file not restored", err)
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	if f.send(q, "runtime-status")["files"] != nil {
		t.Fatal("disabled channel still reported")
	}
	f.send(zoneInput{Op: "file-link"}, "file-link")
	out := f.inFlush(61)
	if len(out) != 1 || out[0]["uploaded"] != 1 || count() != 2 {
		t.Fatal(out)
	}
	id := out[0]["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Answer: "已收件"}, "completed")
	f.confirm(f.send(zoneInput{Op: "peek"}, "outbox"))
	if count() != 1 {
		t.Fatal("completed transfer retained scratch tree")
	}
	f.z.close()
	if count() != 0 {
		t.Fatal("restored inbox survived close")
	}
}
