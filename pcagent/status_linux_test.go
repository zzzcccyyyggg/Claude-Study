//go:build linux

package pcagent

import (
	"errors"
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
