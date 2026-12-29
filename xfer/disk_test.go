package xfer

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func testDisk(t *testing.T, now func() time.Time) *Server {
	t.Helper()
	s, err := NewDiskServer(now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func TestDiskRoundTrip(t *testing.T) {
	now := time.Unix(1699999999, 123)
	s := testDisk(t, func() time.Time { return now })
	ctx := t.Context()
	c := s.Client(permit)
	data := bytes.Repeat([]byte{0, 1, 255, '\n'}, ChunkSize+3)
	name := "图片 % 01.jpg"
	if got, err := c.Put(ctx, name, data); err != nil || got != "stored" {
		t.Fatal(got, err)
	}
	if err := s.Publish(name, data); err != nil {
		t.Fatal(err)
	}
	for _, f := range []file{s.in[name], s.out[name]} {
		if f.bytes != nil || f.disk == nil || f.disk.writer != nil {
			t.Fatal("shadow copy or open stage")
		}
		physical, err := os.ReadFile(filepath.Join(f.disk.dir.Name(), f.disk.leaf))
		if err != nil || !bytes.Equal(physical, data) {
			t.Fatal("disk bytes", err)
		}
	}
	expected := Item{name, int64(len(data)), now.UnixNano()}
	now = now.Add(24 * time.Hour)
	if got, err := c.Put(ctx, name, data); got != "exists-same" || err != nil {
		t.Fatal(got, err)
	}
	if _, err := c.Put(ctx, name, nil); err != ErrExistsDifferent {
		t.Fatal(err)
	}
	if n, err := c.Sweep(ctx, 1); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	for _, dir := range []string{"in", "out"} {
		ls, err := c.List(ctx, dir)
		if err != nil || !slices.Equal(ls, []Item{expected}) {
			t.Fatal(ls, err)
		}
	}
	now = now.Add(time.Nanosecond)
	if n, err := c.Sweep(ctx, 1); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if _, err := s.Input(name); err != ErrNotFound {
		t.Fatal(err)
	}
	if got, err := c.GetVerified(ctx, expected, digest(data)); err != nil || !bytes.Equal(got, data) {
		t.Fatal(err)
	}
	if err := s.Publish(name, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Get(ctx, name); err != nil || len(got) != 0 {
		t.Fatal(err)
	}
}

func TestDiskTamperedContent(t *testing.T) {
	s := testDisk(t, nil)
	c := s.Client(permit)
	data := []byte("hello")
	if _, err := c.Put(t.Context(), "in", data); err != nil {
		t.Fatal(err)
	}
	if err := s.Publish("out", data); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*diskFile{s.in["in"].disk, s.out["out"].disk} {
		if err := p.dir.WriteFile(p.leaf, []byte("other"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.Input("in"); got != nil || err != ErrBadHash {
		t.Fatal("damaged input", err)
	}
	if got, err := c.Get(t.Context(), "out"); got != nil || err != ErrBadHash {
		t.Fatal("damaged output", err)
	}
	for _, candidate := range [][]byte{data, []byte("other")} {
		if _, err := c.Put(t.Context(), "in", candidate); err != ErrExistsDifferent {
			t.Fatal("accepted damaged duplicate", err)
		}
	}
	p := s.out["out"].disk
	if err := p.dir.WriteFile(p.leaf, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Get(t.Context(), "out"); got != nil || err != ErrBadHash {
		t.Fatal("truncated", err)
	}
	// Replacement by another file with the same name, size and content
	// must still fail the object identity test.
	if err := p.dir.Rename(p.leaf, "old"); err != nil {
		t.Fatal(err)
	}
	if err := p.dir.WriteFile(p.leaf, data, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Get(t.Context(), "out"); got != nil || err != ErrUnavailable {
		t.Fatal("replaced", err)
	}
	if ls, err := c.List(t.Context(), "out"); err != nil || len(ls) != 0 {
		t.Fatal("replacement leaked", ls, err)
	}
}

func diskLeaves(t *testing.T, dir *os.Root) []os.DirEntry {
	t.Helper()
	entries, err := os.ReadDir(dir.Name())
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestDiskAbortedUpload(t *testing.T) {
	s := testDisk(t, nil)
	ctx := t.Context()
	data := bytes.Repeat([]byte{'x'}, ChunkSize+3)
	for _, q := range []struct {
		n    string
		hash string
		code Error
	}{
		{"65540", digest(data), ErrBadSize},
		{"65539", digest(nil), ErrBadHash},
	} {
		_, code := s.put(ctx, permit, []string{"name", q.n, q.hash}, bytes.NewReader(data))
		if code != q.code || len(s.in) != 0 || len(diskLeaves(t, s.disk.in)) != 0 {
			t.Fatal("stage leaked", code)
		}
	}
	for _, want := range []Error{ErrUnreachable, ErrUnavailable} {
		grant := func() error {
			entries := diskLeaves(t, s.disk.in)
			if len(entries) != 1 {
				t.Fatal("missing temporary file")
			}
			if got := s.list("in")["items"].([]Item); len(got) != 0 {
				t.Fatal("uncommitted listing", got)
			}
			if _, err := s.Input("name"); err != ErrNotFound {
				t.Fatal("uncommitted input", err)
			}
			if want == ErrUnreachable {
				return ErrUnreachable
			}
			if err := s.disk.in.WriteFile(entries[0].Name(), bytes.Repeat([]byte{'y'}, len(data)), 0600); err != nil {
				t.Fatal(err)
			}
			return nil
		}
		_, code := s.put(ctx, grant, []string{"name", "65539", digest(data)}, bytes.NewReader(data))
		if code != want || len(s.in) != 0 || len(diskLeaves(t, s.disk.in)) != 0 {
			t.Fatal("unexpected stage", code, want)
		}
	}
}

func TestDiskStagesAndClose(t *testing.T) {
	now := time.Unix(1700000000, 0)
	s := testDisk(t, func() time.Time { return now })
	client := s.Client(permit)
	ctx := t.Context()
	_, _, code := s.reserve("name", digest(nil), MaxDirectorySize)
	if code != "" {
		t.Fatal(code)
	}
	if _, err := client.Put(ctx, "x", []byte{1}); err != ErrFull {
		t.Fatal("quota", err)
	}
	now = now.Add(time.Hour)
	if n, err := client.Sweep(ctx, 1); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	now = now.Add(time.Nanosecond)
	if n, err := client.Sweep(ctx, 1); n != 1 || err != nil || len(diskLeaves(t, s.disk.in)) != 0 {
		t.Fatal(n, err)
	}
	if _, err := client.Put(ctx, "x", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Publish("x", nil); err != nil {
		t.Fatal(err)
	}
	path := s.disk.root.Name()
	_, code = s.put(ctx, func() error {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		return nil
	}, []string{"other", "0", digest(nil)}, bytes.NewReader(nil))
	if code != ErrUnavailable {
		t.Fatal(code)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("private tree retained", err)
	}
	_, a := client.Put(ctx, "x", nil)
	_, b := client.Get(ctx, "x")
	_, c := client.List(ctx, "out")
	_, d := client.Sweep(ctx, 1)
	_, e := s.Input("x")
	for _, err := range []error{a, b, c, d, e, s.Publish("x", nil)} {
		if err != ErrUnavailable {
			t.Fatal("closed", err)
		}
	}
	m := NewServer(nil)
	if m.Close() != nil || m.Publish("x", nil) != nil {
		t.Fatal("memory close")
	}
}

func TestDiskNamesAndIsolation(t *testing.T) {
	s := testDisk(t, nil)
	other := testDisk(t, nil)
	ctx := t.Context()
	rawNames := []string{"A", "a", "NUL", "CON", "data:stream", "%2F.txt", "猫🐱.jpg"}
	client := s.Client(permit)
	for _, name := range rawNames {
		if result, err := client.Put(ctx, name, []byte(name)); err != nil || result != "stored" {
			t.Fatal(name, result, err)
		}
		if _, err := other.Input(name); err != ErrNotFound {
			t.Fatal("cross-server read", err)
		}
		if v, err := s.Input(name); err != nil || string(v) != name {
			t.Fatal("wrong bytes", name, err)
		}
	}
	for _, entry := range diskLeaves(t, s.disk.in) {
		if slices.Contains(rawNames, entry.Name()) {
			t.Fatal("logical name on disk")
		}
	}
	for _, name := range []string{"../file", "a\\b", "a/b", ".hidden", "x."} {
		if _, err := client.Put(ctx, name, nil); err != ErrBadName {
			t.Fatal(name, err)
		}
	}
	if err := other.Publish("x", []byte("keep")); err != nil {
		t.Fatal(err)
	}
	p := other.out["x"].disk
	// Platforms without permission to create symlinks still verify
	// independent cleanup and anti-aliasing above.
	if err := os.Symlink(filepath.Join(p.dir.Name(), p.leaf), filepath.Join(s.disk.in.Name(), "extra")); err != nil {
		t.Log("symlink unavailable on this host")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if body, err := other.Client(permit).Get(ctx, "x"); err != nil || string(body) != "keep" {
		t.Fatal(err)
	}
}

func TestDiskConcurrentNoOverwrite(t *testing.T) {
	s := testDisk(t, nil)
	const count = 12
	type result struct {
		data []byte
		h    header
		code Error
	}
	results := make(chan result, count)
	ready := make(chan struct{}, count)
	release := make(chan struct{})
	ctx := t.Context()
	for i := range count {
		go func() {
			data := []byte{byte(i % 2)}
			h, code := s.put(ctx, func() error { ready <- struct{}{}; <-release; return nil }, []string{"same", "1", digest(data)}, bytes.NewReader(data))
			results <- result{data, h, code}
		}()
	}
	for range count {
		select {
		case <-ready:
		case r := <-results:
			close(release)
			t.Fatal("failed before commit", r.code)
		}
	}
	close(release)
	stored := 0
	for range count {
		r := <-results
		winner, err := s.Input("same")
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case !bytes.Equal(winner, r.data):
			if r.code != ErrExistsDifferent {
				t.Fatal(r.code)
			}
		case r.code != "":
			t.Fatal(r.code)
		case r.h["result"] == "stored":
			stored++
		case r.h["result"] != "exists-same":
			t.Fatal(r.h)
		}
	}
	if stored != 1 || len(diskLeaves(t, s.disk.in)) != 1 {
		t.Fatal("not a single winner", stored)
	}
}
