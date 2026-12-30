package main

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
	"wscompute/gate"
	"wscompute/station"
	"wscompute/wxbridge"
)

func pauseReceiver(t *testing.T) (*collectionFlow, *localSlot, zoneInput, []byte, string) {
	t.Helper()
	scratch := t.TempDir()
	f := collectionStart(t, false)
	s := newTestProcess(t, scratch)
	f.z.slots[1] = s
	raw := make([]byte, 520<<10)
	rng := rand.New(rand.NewPCG(9, 2))
	for i := range raw {
		raw[i] = 'a' + byte(rng.Uint32N(26))
	}
	msg := dispatchMsg("doc", "")
	msg.Message.Attachment = &wxbridge.Attachment{Name: "样本.txt", Data: raw}
	f.send(msg, "buffer")
	f.send(dispatchMsg("caption", "@codex 打包"), "buffer")
	id := f.send(zoneInput{Op: "advance", Seconds: 4}, "flushed")["items"].([]row)[0]["id"].(string)
	act := zoneInput{Op: "act", Task: "ZIP打包", ID: id, Mode: "background"}
	job := f.send(act, "submitted")["job"].(string)
	q := zoneInput{Op: "wait", ID: job, Mode: "interrupt-download"}
	before := len(f.z.history.Events)
	first := f.send(q, "interrupted")
	if first["saved_blocks"] != 1 || first["receiver_process"] != true || first["saved_bytes"].(int64) <= station.InlineBytes || slices.Contains(first["requests"].([]string), "sum") || len(f.z.history.Events) != before || !f.z.hasPendingJob() || len(f.z.offers) != 0 {
		t.Fatal("interruption exposed a result or consumed the job", first)
	}
	dir := s.receivers[job].dir
	if dir == "" {
		t.Fatal("missing receiver state")
	}
	if _, e := os.Lstat(filepath.Join(dir, receiverFile)); !os.IsNotExist(e) {
		t.Fatal("published before whole-file verification")
	}
	meta, e := os.ReadFile(filepath.Join(dir, receiverFile+".传输中.json"))
	if e != nil || !bytes.Contains(meta, []byte(`"done":[[0,0]]`)) {
		t.Fatal("missing first block", e)
	}
	f.reject(act)
	f.reject(zoneInput{Op: "cancel", ID: job, Mode: q.Mode})
	f.reject(zoneInput{Op: "wait", ID: job, Mode: "unknown"})
	q.Mode = ""
	return f, s, q, raw, dir
}

func TestPCReceiverRestart(t *testing.T) {
	f, s, q, raw, dir := pauseReceiver(t)
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(q)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	final := f.send(q, "completed")
	if final["receiver_process"] != true || final["resumed_blocks"] != 1 || !slices.Equal(final["requests"].([]string), []string{"wait", "get", "xfer.pc", "sum"}) {
		t.Fatal(final)
	}
	f.reject(q)
	if _, e := os.Stat(dir); !os.IsNotExist(e) || len(s.receivers) != 0 {
		t.Fatal("completed job left staging files", e)
	}
	h := f.z.history.Events
	checkPackedResult(t, h[len(h)-1].Outcome.Job.File.Data, raw)
	f.restart()
	if f.z.jobsLost || f.z.hasPendingJob() || len(f.z.slots) != 0 {
		t.Fatal("restarted a completed transfer")
	}
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	if f.send(zoneInput{Op: "peek"}, "outbox")["file"] == nil {
		t.Fatal("completed result missing")
	}
}

func TestPCReceiverCorruption(t *testing.T) {
	f, s, q, _, dir := pauseReceiver(t)
	p := filepath.Join(dir, receiverFile+".传输中")
	data, e := os.ReadFile(p)
	if e != nil || len(data) == 0 {
		t.Fatal(e)
	}
	data[0] ^= 0x40
	if e = os.WriteFile(p, data, 0600); e != nil {
		t.Fatal(e)
	}
	row := f.send(q, "failed")
	if !slices.Contains(row["requests"].([]string), "sum") || len(s.receivers) > 0 || len(f.z.offers) != 0 || f.z.hasPendingJob() {
		t.Fatal(row)
	}
	if _, e = os.Lstat(dir); !os.IsNotExist(e) {
		t.Fatal("corrupt staged state retained")
	}
	f.restart()
	f.reject(q)
}

func TestPCReceiverCleanupOnStationLoss(t *testing.T) {
	f, s, q, _, dir := pauseReceiver(t)
	s.close()
	delete(f.z.slots, 1)
	if _, e := os.Lstat(dir); !os.IsNotExist(e) {
		t.Fatal("staging survived station close")
	}
	f.restart()
	if !f.z.jobsLost || f.z.hasPendingJob() {
		t.Fatal("missing station job resumed")
	}
	f.reject(q)
	f.restart()
	if f.z.jobsLost {
		t.Fatal("repeated loss notification")
	}
}

func TestPCReceiverReplacement(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "zones-recv-test")
	old := filepath.Join(parent, "old")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	f, e := os.Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	info, e := f.Stat()
	f.Close()
	if e != nil {
		t.Fatal(e)
	}
	s := newSlot()
	scratch := receiverScratch{dir: dir, info: info}
	s.receivers = map[string]receiverScratch{"run": scratch}
	if e = os.Rename(dir, old); e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	other := filepath.Join(dir, receiverFile)
	if e = os.WriteFile(other, []byte("other"), 0600); e != nil {
		t.Fatal(e)
	}
	if root, e := scratch.open(); e == nil {
		root.Close()
		t.Fatal("opened a new directory at the same path")
	}
	s.clearReceiver("run")
	if data, e := os.ReadFile(other); e != nil || string(data) != "other" || len(s.receivers) != 1 {
		t.Fatal("removed someone else's file", e)
	}
	if e = os.Rename(dir, filepath.Join(parent, "replacement")); e != nil {
		t.Fatal(e)
	}
	if e = os.Rename(old, dir); e != nil {
		t.Fatal(e)
	}
	extra := filepath.Join(dir, "unrelated.txt")
	if e = os.WriteFile(extra, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	s.clearReceiver("run")
	if data, e := os.ReadFile(extra); e != nil || string(data) != "keep" || len(s.receivers) != 1 {
		t.Fatal("swept unrelated data", e)
	}
	if e = os.Remove(extra); e != nil {
		t.Fatal(e)
	}
	s.clearReceiver("run")
	if len(s.receivers) != 0 {
		t.Fatal("cleanup did not retry")
	}
}

func TestPCReceiverUnexpectedExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestPCReceiverEarlyExit$")
	cmd.Env = append(os.Environ(), "WSCOMPUTE_RECEIVER_EXIT=1")
	_, e = runPCReceiver(ctx, cmd, receiveRequest{Grant: gate.DownloadGrant{Lanes: 1}}, func(net.Conn) { t.Error("unexpected lane") })
	if !errors.Is(e, gate.ErrLocalStreamsBroken) {
		t.Fatal("lost peer consumed pending job", e)
	}
	cancel()
	if !errors.Is(receiverLinkFailure(ctx, net.ErrClosed), context.Canceled) {
		t.Fatal("cancellation treated as disconnect")
	}
}

func TestPCReceiverEarlyExit(t *testing.T) {
	if os.Getenv("WSCOMPUTE_RECEIVER_EXIT") == "1" {
		os.Exit(2)
	}
}

func TestPCReceiverTraceBounds(t *testing.T) {
	info := gate.DownloadGrant{Size: station.ChunkSize + 1, Lanes: 2}
	r := receiveResult{OK: true, Reused: 1, Trace: []string{"xfer.pc", "xfer.pc", "want", "sum"}}
	if !validReceiveTrace(info, r) {
		t.Fatal("valid partial resume rejected")
	}
	for _, bad := range [][]string{{}, {"xfer.pc", "sum"}, {"xfer.pc", "xfer.pc", "sum"}, {"xfer.pc", "xfer.pc", "want", "run", "sum"}, {"xfer.pc", "xfer.pc", "want", "sum", "sum"}} {
		r.Trace = bad
		if validReceiveTrace(info, r) {
			t.Fatal("invalid receipt accepted", bad)
		}
	}
}
