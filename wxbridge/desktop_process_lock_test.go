package wxbridge

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDesktopProcessLockOwnsHandleAndReleasesOnClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wechat.lock")
	first, err := AcquireDesktopProcessLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if first.Path() != filepath.Clean(path) {
		t.Fatalf("path = %q", first.Path())
	}
	if _, err := AcquireDesktopProcessLock(path); !errors.Is(err, ErrDesktopProcessBusy) {
		t.Fatalf("second acquire = %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := AcquireDesktopProcessLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopProcessLockRejectsInvalidPath(t *testing.T) {
	if _, err := AcquireDesktopProcessLock("relative.lock"); !errors.Is(err, ErrDesktopProcessInput) {
		t.Fatalf("relative path = %v", err)
	}
	if _, err := AcquireDesktopProcessLock(filepath.Join(t.TempDir(), "missing", "wechat.lock")); !errors.Is(err, ErrDesktopProcessUnsafe) {
		t.Fatalf("missing parent = %v", err)
	}
}

func TestDesktopProcessLockRejectsAncestorSymlink(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := AcquireDesktopProcessLock(filepath.Join(link, "wechat.lock")); !errors.Is(err, ErrDesktopProcessUnsafe) {
		t.Fatalf("ancestor symlink = %v", err)
	}
}

func TestDesktopProcessLockRejectsWritableAncestor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows ACLs are not represented by FileMode")
	}
	dir := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(dir, 0777); err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireDesktopProcessLock(filepath.Join(dir, "wechat.lock")); !errors.Is(err, ErrDesktopProcessUnsafe) {
		t.Fatalf("writable ancestor = %v", err)
	}
}
