//go:build linux

package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
)

// Only the child changes its soft per-file limit. Its output goes to a
// pipe, so a short write cannot truncate the enclosing go test report.
func TestNativeArchiveShortWrite(t *testing.T) {
	const marker = "WSCOMPUTE_ARCHIVE_TEST_CHILD"
	if os.Getenv(marker) == "short-write" {
		signal.Ignore(syscall.SIGXFSZ)
		runUnsentFailure(t, limitUnsentWrite, "", "answer")
		return
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(t.Context(), bin, "-test.run=^TestNativeArchiveShortWrite$", "-test.v", "-test.timeout=90s")
	child.Env = append(os.Environ(), marker+"=short-write")
	raw, err := child.CombinedOutput()
	if err != nil || !bytes.HasSuffix(bytes.TrimSpace(raw), []byte("PASS")) || bytes.Contains(raw, []byte("--- SKIP:")) {
		t.Fatalf("short write process: %v\n%s", err, raw)
	}
	n := 0
	for line := range bytes.Lines(raw) {
		_, data, ok := bytes.Cut(line, []byte("archive-collision "))
		if ok {
			t.Logf("archive-short %s", bytes.TrimSpace(data))
			n++
		}
	}
	if n != 8 {
		t.Fatalf("got %d of 8 live and stored observations", n)
	}
}

func limitUnsentWrite(t *testing.T, z *zoneSession, _ string) func(bool) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	if z.archive.disk != nil || z.openReplyArchive() != nil {
		t.Fatal("expected a new scratch archive")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || !entries[0].IsDir() {
		t.Fatal("unexpected archive root", err)
	}
	archive := filepath.Join(dir, entries[0].Name())
	serial := z.archive.serial
	var original syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &original); err != nil {
		t.Fatal(err)
	}
	const limit = 7
	armed := false
	restore := func() {
		if armed {
			if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &original); err != nil {
				t.Fatal(err)
			}
			armed = false
		}
	}
	t.Cleanup(restore)
	return func(attempted bool) {
		t.Helper()
		if !attempted {
			if armed || z.archiveFault || z.archive.serial != serial || len(z.archive.disk.Entries()) != 0 {
				t.Fatal("premature archive")
			}
			short := original
			short.Cur = limit
			if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &short); err != nil {
				t.Fatal(err)
			}
			armed = true
			// Confirm the guest actually enforces a partial write before
			// observing the next archive write under this same limit.
			probe, err := os.CreateTemp(dir, "probe-*")
			if err != nil {
				t.Fatal(err)
			}
			n, writeErr := probe.Write([]byte("synthetic control"))
			closeErr := probe.Close()
			data, readErr := os.ReadFile(probe.Name())
			if n != limit || !errors.Is(writeErr, syscall.EFBIG) && !errors.Is(writeErr, io.ErrShortWrite) ||
				closeErr != nil || readErr != nil || string(data) != "synthet" {
				t.Fatal("file limit did not cause a short write", n, writeErr, closeErr, readErr)
			}
			return
		}
		restore()
		a := &z.archive
		if !z.archiveFault || a.serial != serial+1 || len(a.disk.Entries()) != 0 ||
			len(a.records) != 0 || z.unsentCount() != 0 {
			t.Fatal("partial record was indexed")
		}
		scopes, err := os.ReadDir(archive)
		if err != nil || len(scopes) != 1 || !scopes[0].IsDir() {
			t.Fatal("missing archive attempt", err)
		}
		left, err := os.ReadDir(filepath.Join(archive, scopes[0].Name()))
		if err != nil || len(left) != 0 {
			t.Fatal("partial data survived", err)
		}
	}
}
