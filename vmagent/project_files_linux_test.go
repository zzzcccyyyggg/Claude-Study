package vmagent

import (
	"errors"
	"os"
	"syscall"
	"testing"

	"wscompute/vmproto"
)

// All objects, including the unopened FIFO, live in the private test root.
func TestDiskProjectLinuxOutputAndModes(t *testing.T) {
	f := newDiskFixture(t)
	f.put("src/output", "guest result")
	if err := os.Chmod(f.local("src/output"), 0640); err != nil {
		t.Fatal(err)
	}
	before := f.stat("src/output")
	if err := syscall.Mkfifo(f.local("src/live"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("output", f.local("src/manual")); err != nil {
		t.Fatal(err)
	}
	program := file("src/program", "first")
	program.Exec = true
	entries := []entry{{Path: "src", Kind: "dir"}, program, {Path: "src/current", Kind: "link", Target: "program"}}
	f.plan(entries, "first")
	f.step(request{Op: "commit"})
	if mode := f.stat("src/program").Mode().Perm(); mode != 0700 {
		t.Fatalf("new executable mode %o", mode)
	}
	entries[1] = file("src/program", "second")
	f.plan(entries, "second")
	f.step(request{Op: "commit"})
	f.verify("src/output", "guest result", before)
	if mode := f.stat("src/output").Mode().Perm(); mode != 0640 {
		t.Fatalf("guest mode changed to %o", mode)
	}
	if mode := f.stat("src/program").Mode().Perm(); mode != 0600 {
		t.Fatalf("new file mode %o", mode)
	}
	if st, err := os.Lstat(f.local("src/live")); err != nil || st.Mode()&os.ModeNamedPipe == 0 {
		t.Fatal("FIFO replaced", err)
	}
	for name, target := range map[string]string{"src/manual": "output", "src/current": "program"} {
		if got, err := os.Readlink(f.local(name)); err != nil || got != target {
			t.Fatal(name, got, err)
		}
	}
	f.verify("src/current", "second", nil)
}

func TestDiskProjectLinuxLinkParentChange(t *testing.T) {
	f := newDiskFixture(t)
	f.put("src/a", "old")
	original := f.stat("src/a")
	f.plan([]entry{{Path: "src", Kind: "dir"}, file("src/a", "new")}, "new")
	if err := os.Rename(f.local("src"), f.local("renamed")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("renamed", f.local("src")); err != nil {
		t.Fatal(err)
	}
	var changed *vmproto.Error
	if _, err := f.send(request{Op: "commit"}); !errors.As(err, &changed) || changed.Code != "sync_changed" {
		t.Fatalf("link parent changed: %v", err)
	}
	f.step(request{Op: "abort"})
	f.verify("renamed/a", "old", original)
	if target, err := os.Readlink(f.local("src")); err != nil || target != "renamed" {
		t.Fatal(target, err)
	}
}

func TestDiskProjectLinuxLinkResolution(t *testing.T) {
	f := newDiskFixture(t)
	f.put("a", "old")
	if err := os.Symlink("b", f.local("generated")); err != nil {
		t.Fatal(err)
	}
	// A two-link cycle would form only in combination with the guest's
	// untracked sibling. Neither the sibling nor the ordinary file may change.
	f.plan([]entry{file("a", "new"), {Kind: "link", Path: "b", Target: "generated"}}, "new")
	if _, err := f.send(request{Op: "commit"}); err == nil {
		t.Fatal("accepted a cyclic destination")
	}
	f.step(request{Op: "abort"})
	f.verify("a", "old", nil)
	if target, err := os.Readlink(f.local("generated")); err != nil || target != "b" {
		t.Fatal(target, err)
	}
	if _, err := os.Lstat(f.local("b")); !os.IsNotExist(err) {
		t.Fatal("published bad link", err)
	}
}
