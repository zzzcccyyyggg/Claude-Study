package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"wscompute/xfer"
)

func xferChild(t *testing.T) (*xfer.PipeWorker, *os.Process, string) {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"TEMP", "TMP", "TMPDIR"} {
		t.Setenv(key, dir)
	}
	w, process, err := startXferProcess()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if process == nil || process.Pid == os.Getpid() || !w.Connected() {
		t.Fatal("missing dedicated worker")
	}
	return w, process, dir
}

func TestXferProcessIsolation(t *testing.T) {
	w, _, dir := xferChild(t)
	now := time.Unix(1700000000, 9001)
	open := func() *xfer.Server {
		s, e := w.Open(func() time.Time { return now })
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	s1, s2 := open(), open()
	ctx := t.Context()
	allow := func() error { return nil }
	name := "同名 % 文件.txt"
	data := bytes.Repeat([]byte{0, 255, 10, 13, 'A'}, (1<<20)/5+1)
	c := s1.Client(allow)
	if status, err := c.Put(ctx, name, data); err != nil || status != "stored" {
		t.Fatal(status, err)
	}
	if body, err := s1.Input(name); err != nil || !bytes.Equal(body, data) {
		t.Fatal("input", err)
	}
	if _, err := s2.Input(name); err != xfer.ErrNotFound {
		t.Fatal("cross-area input", err)
	}
	if err := s2.Publish(name, data); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(ctx, name); err != xfer.ErrNotFound {
		t.Fatal("cross-area output", err)
	}
	client := s2.Client(allow)
	items, err := client.List(ctx, "out")
	if err != nil || len(items) != 1 || items[0].MTimeNS != now.UnixNano() {
		t.Fatal("logical clock", err)
	}
	if raw, err := client.GetVerified(ctx, items[0], digestFile(data)); err != nil || !bytes.Equal(raw, data) {
		t.Fatal("verified bytes", err)
	}
	matches, err := filepath.Glob(filepath.Join(dir, "wscompute-xfer-*", "out", "file-*"))
	if err != nil || len(matches) != 1 {
		t.Fatal("expected exactly one disk output", err)
	}
	if err := os.WriteFile(matches[0], bytes.Repeat([]byte{1}, len(data)), 0600); err != nil {
		t.Fatal(err)
	}
	if raw, err := client.Get(ctx, name); err != xfer.ErrBadHash || raw != nil {
		t.Fatal("tampered body", err)
	}
	if err := s1.Close(); err != nil {
		t.Fatal(err)
	}
	if !w.Connected() {
		t.Fatal("closing one area retired its siblings")
	}
	if err := w.Close(); err != nil || w.Connected() {
		t.Fatal("worker shutdown", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("remaining roots after EOF", len(entries), err)
	}
	if _, err := client.List(ctx, "out"); err != xfer.ErrUnreachable {
		t.Fatal("reused closed transport", err)
	}
}

func TestXferProcessRevocation(t *testing.T) {
	w, _, _ := xferChild(t)
	server, err := w.Open(nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	grants := 0
	c := server.Client(func() error {
		grants++
		if grants == 2 {
			return errNoTurn
		}
		return nil
	})
	if _, err := c.Put(ctx, "upload", []byte("data")); err != xfer.ErrUnreachable || grants != 2 {
		t.Fatal(grants, err)
	}
	if _, err := server.Input("upload"); err != xfer.ErrNotFound {
		t.Fatal("withdrawn input committed", err)
	}
	if word, err := c.Put(ctx, "upload", []byte("accepted")); err != nil || word != "stored" {
		t.Fatal(word, err)
	}
	if err := server.Publish("output", []byte("reply")); err != nil {
		t.Fatal(err)
	}
	grants = 0
	if body, err := c.Get(ctx, "output"); err != xfer.ErrUnreachable || body != nil {
		t.Fatal("disclosed despite revocation", err)
	}
	if !w.Connected() {
		t.Fatal("revocation lost other channel state")
	}
}

func TestXferProcessExit(t *testing.T) {
	w, child, _ := xferChild(t)
	s, err := w.Open(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Publish("out", []byte("data")); err != nil {
		t.Fatal(err)
	}
	if err := child.Kill(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for w.Connected() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if w.Connected() {
		t.Fatal("worker exit went undetected")
	}
	if data, err := s.Client(func() error { return nil }).Get(t.Context(), "out"); err != xfer.ErrUnreachable || data != nil {
		t.Fatal("read from disconnected child", err)
	}
	f := collectionStart(t, false)
	z := f.z
	z.xferWorker, z.inbox = w, s
	view := f.send(zoneInput{Op: "runtime-status"}, "runtime-status")
	if view["transfer"].(row)["connected"] != false || view["files"] != nil {
		t.Fatal("lost receiver cannot report file counts", view)
	}
	if _, err := z.openXfer(nil); err != xfer.ErrUnreachable {
		t.Fatal("replaced allocation with an empty worker", err)
	}
}
