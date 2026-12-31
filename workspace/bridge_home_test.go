package workspace

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func bridgeHomeDir(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func requireBridgeHomeError(t *testing.T, root, user string, want error) {
	t.Helper()
	raw, err := ReadBridgeHome(root, user)
	if err != want || raw != nil {
		t.Fatalf("want %v with nil data, got %v and %d bytes", want, err, len(raw))
	}
}

func TestReadBridgeHomeBounds(t *testing.T) {
	root := bridgeHomeDir(t)
	for _, user := range []string{"ws01", "ws08", "study_2"} {
		dir := filepath.Join(root, user, ".wxbridge")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(dir, "status.json")
		doc := []byte(`{"state":"wrong-chat","updatedAt":17,"manual":true,"contacts":0,"extra":"omitted"}`)
		full := append(doc, bytes.Repeat([]byte(" "), BridgeStatusLimit-len(doc))...)
		for _, want := range [][]byte{{}, {0xff}, doc, full} {
			if err := os.WriteFile(name, want, 0600); err != nil {
				t.Fatal(err)
			}
			raw, err := ReadBridgeHome(root, user)
			if err != nil || raw == nil || !bytes.Equal(raw, want) {
				t.Fatalf("wanted %d bytes, got %d, %v", len(want), len(raw), err)
			}
			got := ParseBridgeStatus(raw, 20)
			if len(raw) < 2 {
				if got.State != "unknown" {
					t.Fatal(got)
				}
			} else if got.State != "wrong-chat" || got.Age == nil || *got.Age != 3 ||
				got.Manual == nil || !*got.Manual || got.Contacts == nil || *got.Contacts != 0 {
				t.Fatal(got)
			}
		}
		if err := os.WriteFile(name, append(full, ' '), 0600); err != nil {
			t.Fatal(err)
		}
		requireBridgeHomeError(t, root, user, ErrHomeNotOurs)
	}
}

func TestReadBridgeHomeUnavailable(t *testing.T) {
	root := bridgeHomeDir(t)
	for _, user := range []string{"", ".", "..", "root", "ws00", "ws01f", "other/user", `a\b`, "ab\x00"} {
		requireBridgeHomeError(t, root, user, ErrInvalid)
	}
	for _, bad := range []string{"", "x\x00", "../anything", "//invalid/share"} {
		requireBridgeHomeError(t, bad, "ws01", ErrInvalid)
	}
	path := filepath.Join(root, "homes")
	for _, part := range []string{"homes", "ws02", ".wxbridge", "status.json"} {
		requireBridgeHomeError(t, path, "ws02", ErrHomeMissing)
		root = filepath.Join(root, part)
		if err := os.WriteFile(root, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		if part != "status.json" {
			requireBridgeHomeError(t, path, "ws02", ErrHomeUnreadable)
		}
		if err := os.Remove(root); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
	}
	requireBridgeHomeError(t, path, "ws02", ErrHomeNotOurs)
}

func TestReadBridgeHomeLinks(t *testing.T) {
	base := bridgeHomeDir(t)
	root := filepath.Join(base, "parent", "homes")
	dir := filepath.Join(root, "ws01", ".wxbridge")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "status.json")
	if err := os.WriteFile(name, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{name, dir, filepath.Dir(dir), root, filepath.Dir(root)} {
		if err := os.Rename(p, p+".real"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(p+".real", p); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		requireBridgeHomeError(t, root+string(filepath.Separator), "ws01", ErrHomeUnreadable)
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(p+".real", p); err != nil {
			t.Fatal(err)
		}
	}
}
