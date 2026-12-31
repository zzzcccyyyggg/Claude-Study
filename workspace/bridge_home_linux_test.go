package workspace

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestReadBridgeHomeFIFO(t *testing.T) {
	root := bridgeHomeDir(t)
	dir := filepath.Join(root, "custom", ".wxbridge")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "status.json"), 0600); err != nil {
		t.Fatal(err)
	}
	requireBridgeHomeError(t, root, "custom", ErrHomeNotOurs)
}

func TestReadBridgeHomeOwner(t *testing.T) {
	root := bridgeHomeDir(t)
	home := filepath.Join(root, "ws03")
	dir := filepath.Join(home, ".wxbridge")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "status.json")
	if err := os.WriteFile(name, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		// Ordinary users cannot assign a different UID. Verify that an
		// access failure has a different result than a missing file.
		if err := os.Chmod(name, 0); err != nil {
			t.Fatal(err)
		}
		requireBridgeHomeError(t, root, "ws03", ErrHomeUnreadable)
		return
	}
	if err := os.Chown(home, 1001, -1); err != nil {
		t.Fatal(err)
	}
	requireBridgeHomeError(t, root, "ws03", ErrHomeNotOurs)
	if err := os.Chown(name, 1001, -1); err != nil {
		t.Fatal(err)
	}
	// It is the owner of the home, not .wxbridge, that matters.
	if _, err := ReadBridgeHome(root, "ws03"); err != nil {
		t.Fatal(err)
	}
}
