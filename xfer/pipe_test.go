package xfer

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

func testPipeWorker(t *testing.T) (*PipeWorker, string) {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"TEMP", "TMP", "TMPDIR"} {
		t.Setenv(key, dir)
	}
	parent, child := net.Pipe()
	worker := NewPipeWorker(parent)
	done := make(chan error, 1)
	go func() {
		defer child.Close()
		done <- ServePipeWorker(child, child)
	}()
	t.Cleanup(func() {
		if err := worker.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
		if roots, err := os.ReadDir(dir); err != nil || len(roots) != 0 {
			t.Error("leaked root", len(roots), err)
		}
	})
	return worker, dir
}

func TestPipeWorkerAreas(t *testing.T) {
	worker, root := testPipeWorker(t)
	now := time.Unix(1700000000, 123)
	s, err := worker.Open(func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	other, err := worker.Open(nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.disk != nil || s.in != nil || s.out != nil || s.pipe == nil {
		t.Fatal("parent materialized a disk store")
	}
	ctx := t.Context()
	c := s.Client(permit)
	data := bytes.Repeat([]byte{0, 1, 10, 13, 255}, ChunkSize+5)
	name := "资料 +%~.txt"
	if got, err := c.Put(ctx, name, data); err != nil || got != "stored" {
		t.Fatal(got, err)
	}
	if got, err := c.Put(ctx, name, data); err != nil || got != "exists-same" {
		t.Fatal(got, err)
	}
	if _, err := c.Put(ctx, name, nil); err != ErrExistsDifferent {
		t.Fatal(err)
	}
	if _, err := c.Get(ctx, name); err != ErrNotFound {
		t.Fatal("wrong direction", err)
	}
	if got, err := s.Input(name); err != nil || !bytes.Equal(got, data) {
		t.Fatal("input", err)
	}
	if _, err := other.Input(name); err != ErrNotFound {
		t.Fatal("scope crossed", err)
	}
	if r, err := other.Client(permit).Put(ctx, name, nil); r != "stored" || err != nil {
		t.Fatal(r, err)
	}
	if err := s.Publish(name, data); err != nil {
		t.Fatal(err)
	}
	item := Item{Name: name, Size: int64(len(data)), MTimeNS: now.UnixNano()}
	if got, err := c.GetVerified(ctx, item, digest(data)); err != nil || !bytes.Equal(got, data) {
		t.Fatal(err)
	}
	if err := s.Publish(name, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Get(ctx, name); err != nil || len(got) != 0 {
		t.Fatal(err)
	}
	if items, err := c.List(ctx, "in"); err != nil || !slices.Equal(items, []Item{item}) {
		t.Fatal(items, err)
	}
	now = now.Add(24 * time.Hour)
	if n, err := c.Sweep(ctx, 1); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	now = now.Add(time.Nanosecond)
	if n, err := c.Sweep(ctx, 1); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if _, err := s.Input(name); err != ErrNotFound {
		t.Fatal(err)
	}
	if current, _ := s.AuditLog(); !bytes.Contains(current, []byte(" put ok ")) ||
		!bytes.Contains(current, []byte(" put exists-different 0")) || bytes.Contains(current, []byte(name)) {
		t.Fatal("missing or unsafe channel audit")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.List(ctx, "out"); err != ErrUnavailable {
		t.Fatal("closed namespace", err)
	}
	if _, err := other.Input(name); err != nil {
		t.Fatal("other namespace", err)
	}
	if dirs, err := filepath.Glob(filepath.Join(root, "wscompute-xfer-*")); err != nil || len(dirs) != 1 {
		t.Fatal("disk count", dirs, err)
	}
	// Leave the other area open. EOF must reclaim it.
}

func TestPipeWorkerRecheck(t *testing.T) {
	w, root := testPipeWorker(t)
	s, err := w.Open(nil)
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte{0xff, 'x'}, ChunkSize+1)
	for _, mode := range []string{"withdraw", "cancel", "empty"} {
		body := data
		if mode == "empty" {
			body = nil
		}
		ctx, cancel := context.WithCancel(t.Context())
		n := 0
		c := s.Client(func() error {
			n++
			if n == 1 {
				return nil
			}
			entries, err := filepath.Glob(filepath.Join(root, "wscompute-xfer-*", "in", tempPrefix+"*"))
			if err != nil || len(entries) != 1 {
				t.Fatal("staged temp missing", err)
			}
			raw, err := os.ReadFile(entries[0])
			if err != nil || !bytes.Equal(raw, body) {
				t.Fatal("staged bytes", err)
			}
			if mode == "cancel" {
				cancel()
				return nil
			}
			return errors.New("withdrawn")
		})
		_, err := c.Put(ctx, "x", body)
		cancel()
		if n != 2 || err != ErrUnreachable {
			t.Fatal(mode, n, err)
		}
		if _, err := s.Input("x"); err != ErrNotFound {
			t.Fatal("unauthorized commit", err)
		}
	}
	if got, err := s.Client(permit).Put(t.Context(), "x", data); err != nil || got != "stored" {
		t.Fatal(got, err)
	}
	if err := s.Publish("x", data); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"get", "ls", "put"} {
		n := 0
		c := s.Client(func() error {
			n++
			if n == 1 {
				return nil
			}
			return errors.New("withdrawn")
		})
		switch mode {
		case "get":
			if raw, err := c.Get(t.Context(), "x"); raw != nil || err != ErrUnreachable || n != 2 {
				t.Fatal(mode, err, n)
			}
		case "ls":
			if rows, err := c.List(t.Context(), "out"); rows != nil || err != ErrUnreachable || n != 2 {
				t.Fatal(mode, err, n)
			}
		case "put":
			if result, err := c.Put(t.Context(), "x", data); err != nil || result != "exists-same" || n != 1 {
				t.Fatal(mode, err, n)
			}
		}
	}
}

func TestPipeWorkerConcurrent(t *testing.T) {
	w, _ := testPipeWorker(t)
	var group sync.WaitGroup
	for i := range 8 {
		group.Go(func() {
			s, err := w.Open(nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer s.Close()
			data := []byte("area-" + strconv.Itoa(i))
			c := s.Client(permit)
			if _, err := c.Put(t.Context(), "shared", data); err != nil {
				t.Error(err)
			}
			got, err := s.Input("shared")
			if err != nil || !bytes.Equal(got, data) {
				t.Error("crossed inputs", err)
			}
			if err := s.Publish("shared", data); err != nil {
				t.Error(err)
			}
			got, err = c.Get(t.Context(), "shared")
			if err != nil || !bytes.Equal(got, data) {
				t.Error("crossed outputs", err)
			}
		})
	}
	group.Wait()
}

func TestPipeWorkerClosedOrMalformed(t *testing.T) {
	w, _ := testPipeWorker(t)
	if w.Close() != nil || w.Connected() {
		t.Fatal("still connected")
	}
	if _, err := w.Open(nil); err != ErrUnreachable {
		t.Fatal(err)
	}
	for _, q := range []pipeFrame{
		{Magic: pipeMagic, Op: pipeChannel, Area: 1, Size: MaxFileSize + 1},
		{Magic: pipeMagic, Op: pipeRelease, Area: 1, Command: maxCommand + 1},
		{Magic: pipeMagic, Op: 7, Area: 1},
		{Magic: pipeMagic, Op: pipeCreate, Area: 0},
		{Magic: pipeMagic, Op: pipeCreate, Area: 1, NSec: 1e9},
		{Magic: 1, Op: pipeCreate, Area: 1},
	} {
		var raw bytes.Buffer
		binary.Write(&raw, binary.BigEndian, q)
		if err := ServePipeWorker(&raw, io.Discard); err != ErrBadRequest {
			t.Fatal(q, err)
		}
	}
}

func TestPipeWorkerUnexpectedBodyOrGrant(t *testing.T) {
	for _, marker := range []uint32{pipeSendBody, pipeRecheck, pipeMaxReply + 1, 0} {
		a, b := net.Pipe()
		w := NewPipeWorker(a)
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer b.Close()
			var req pipeFrame
			if binary.Read(b, binary.BigEndian, &req) == nil {
				_ = binary.Write(b, binary.BigEndian, marker)
			}
		}()
		if _, err := w.Open(nil); err != ErrUnreachable || w.Connected() {
			t.Fatal("invalid exchange kept alive", marker, err)
		}
		<-done
	}
}

func TestPipeWorkerStalledPeer(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	w := NewPipeWorker(a)
	defer w.Close()
	s := &Server{now: time.Now, pipe: &pipeArea{worker: w, id: 1}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := s.Client(permit).List(ctx, "in")
		finished <- err
	}()
	var req pipeFrame
	if err := binary.Read(b, binary.BigEndian, &req); err != nil {
		t.Fatal(err)
	}
	// Withhold the remaining reads and the entire response.
	cancel()
	select {
	case err := <-finished:
		if err != ErrUnreachable || w.Connected() {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stuck on a disconnected worker")
	}
}
