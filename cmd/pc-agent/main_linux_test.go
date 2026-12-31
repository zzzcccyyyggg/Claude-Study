//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"wscompute/pcagent"
)

func TestLockPIDRejectsSymlinkAndHardlink(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "pc-agent.pid")
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("123\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
	if _, err := lockPID(name); err == nil {
		t.Fatal("symlink PID path was accepted")
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(target, name); err != nil {
		t.Fatal(err)
	}
	if _, err := lockPID(name); !errors.Is(err, pcagent.ErrRefused) {
		t.Fatalf("hard-linked PID path error = %v, want ErrRefused", err)
	}
}

func TestLockPIDRejectsMalformedExistingValue(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "pc-agent.pid")
	if err := os.WriteFile(name, []byte("not-a-pid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := lockPID(name); !errors.Is(err, pcagent.ErrRefused) {
		t.Fatalf("malformed PID error = %v, want ErrRefused", err)
	}
}

func TestLockPIDWritesAndReleasesPrivateLock(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "nested", "pc-agent.pid")
	release, err := lockPID(name)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 2 || data[len(data)-1] != '\n' {
		t.Fatalf("PID contents = %q", data)
	}
	release()
	st, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0600 {
		t.Fatalf("PID mode = %o, want 600", st.Mode().Perm())
	}
}
