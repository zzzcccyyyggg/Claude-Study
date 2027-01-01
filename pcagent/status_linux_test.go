//go:build linux

package pcagent

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestValidateGatePathRejectsSymlinkedAncestor(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real", "workspace")
	if err := os.MkdirAll(real, 0700); err != nil {
		t.Fatal(err)
	}
	if err := validateGatePath(filepath.Join(real, "gate.sock")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(root, "real"), link); err != nil {
		t.Fatal(err)
	}
	if err := validateGatePath(filepath.Join(link, "workspace", "gate.sock")); !errors.Is(err, ErrRefused) {
		t.Fatalf("symlinked ancestor error = %v, want ErrRefused", err)
	}
}

func TestValidateGateSocketRejectsWrongMode(t *testing.T) {
	root := t.TempDir()
	name := filepath.Join(root, "gate.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	// Closing a Unix listener unlinks the socket name by default.
	defer l.Close()
	if err := os.Chmod(name, 0660); err != nil {
		t.Fatal(err)
	}
	socket, err := os.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.Lstat(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateGateSocket(socket, dir); err != nil {
		t.Fatalf("valid socket rejected: %v", err)
	}
	alias := filepath.Join(root, "other.sock")
	if err := os.Link(name, alias); err != nil {
		t.Fatal(err)
	}
	if linked, err := os.Lstat(name); err != nil || !errors.Is(validateGateSocket(linked, dir), ErrRefused) {
		t.Fatalf("socket with two names: %v %v", linked, err)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(name, 0600); err != nil {
		t.Fatal(err)
	}
	socket, err = os.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(validateGateSocket(socket, dir), ErrRefused) {
		t.Fatal("socket with private mode was accepted")
	}
}

func TestValidateGatePathRejectsNonDirectoryAncestor(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateGatePath(filepath.Join(file, "gate.sock")); !errors.Is(err, ErrRefused) {
		t.Fatalf("non-directory ancestor error = %v, want ErrRefused", err)
	}
}

func TestValidateGatePathRejectsWritableAncestor(t *testing.T) {
	root := t.TempDir()
	unsafe := filepath.Join(root, "shared")
	if err := os.Mkdir(unsafe, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unsafe, 0777); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(unsafe, "workspace", "gate.sock")
	if err := os.Mkdir(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := validateGatePath(name); !errors.Is(err, ErrRefused) {
		t.Fatalf("writable ancestor error = %v, want ErrRefused", err)
	}
}

func TestValidateGatePathAllowsStickyAncestor(t *testing.T) {
	root := t.TempDir()
	shared := filepath.Join(root, "shared")
	if err := os.Mkdir(shared, 0700); err != nil {
		t.Fatal(err)
	}
	// Go exposes the sticky bit as ModeSticky, outside FileMode.Perm.
	if err := os.Chmod(shared, os.ModeSticky|0777); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(shared); err != nil || st.Mode()&os.ModeSticky == 0 || st.Mode().Perm() != 0777 {
		t.Fatalf("sticky directory was not created: %v %v", st, err)
	}
	name := filepath.Join(shared, "workspace", "gate.sock")
	if err := os.Mkdir(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := validateGatePath(name); err != nil {
		t.Fatalf("sticky ancestor rejected: %v", err)
	}
}
