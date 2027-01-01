package mcpauth

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestTokenDirectoryOwnerOnly(t *testing.T) {
	root := t.TempDir()
	dir, err := EnsureDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(dir) != "mcp-auth" {
		t.Fatalf("unexpected token directory: %s", dir)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dir)
		if err != nil || info.Mode().Perm() != 0700 {
			t.Fatalf("permissions: %v, %v", info, err)
		}
	}
}

func TestRejectLinkedTokenDirectory(t *testing.T) {
	root, target := t.TempDir(), t.TempDir()
	if err := os.Symlink(target, filepath.Join(root, "mcp-auth")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := EnsureDir(root); err == nil {
		t.Fatal("linked token directory was accepted")
	}
}

func TestLocalToolAllowlist(t *testing.T) {
	root := t.TempDir()
	policy := filepath.Join(root, "mcp-policy.json")
	if err := Authorize(root, "files", "search"); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	if err := os.WriteFile(policy, []byte(`{"servers":{"files":["search"]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Authorize(root, "files", "search"); err != nil {
		t.Fatal(err)
	}
	if err := Authorize(root, "other", "search"); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	if err := Authorize(root, "files", "export_oauth_token"); !errors.Is(err, ErrTokenExport) {
		t.Fatal(err)
	}
	if err := os.WriteFile(policy, []byte(`{"servers":{"files":["search","token.export"]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Authorize(root, "files", "search"); err == nil {
		t.Fatal("unsafe policy was accepted")
	}
}
