package fence

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolve(t *testing.T) {
	root := t.TempDir()
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	for path, parts := range map[string][]string{
		"file.txt":         {"file.txt"},
		"sub/new/file.txt": {"sub", "new", "file.txt"},
		`sub\new\file.txt`: {"sub", "new", "file.txt"},
	} {
		got, err := Resolve(root, path)
		if want := filepath.Join(append([]string{realRoot}, parts...)...); err != nil || got != want {
			t.Errorf("Resolve(%q) = %q, %v", path, got, err)
		}
	}
	for _, path := range []string{"", " ", ".", "..", "../../Users", `sub\..\file`,
		`C:\Windows\win.ini`, `\\server\share`, "/etc/passwd", `\file`, "foo:ads", "foo\x00bar"} {
		if _, err := Resolve(root, path); err == nil {
			t.Errorf("Resolve(%q) accepted", path)
		}
	}
	for _, path := range []string{"", "."} {
		if got, err := ResolveDir(root, path); err != nil || got != realRoot {
			t.Errorf("ResolveDir(%q) = %q, %v", path, got, err)
		}
	}
}

func TestSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	for _, path := range []string{"escape", "escape/new-file"} {
		if _, err := Resolve(root, path); err == nil {
			t.Errorf("Resolve(%q) accepted", path)
		}
	}
}
