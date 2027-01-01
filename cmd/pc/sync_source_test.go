package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func syncTestFile(t *testing.T, root, rel string, data []byte) string {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSyncProjectPrivacyAndIgnore(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project")
	syncTestFile(t, root, ".pcignore", []byte("\ufeff# test\n**/*.tmp\n!keep.tmp\n/one\nnested/skip/\n\\#generated\n\\!generated\n"))
	for _, path := range []string{"visible", "one", "nested/one", "nested/skip/data", "nested/temp.tmp", "nested/keep.tmp",
		"sub/.git/HEAD", "a/target/input", "dist/input", ".aws/private", "#generated", "!generated"} {
		syncTestFile(t, root, path, []byte("same fixture"))
	}
	for _, git := range []bool{false, true} {
		src, err := buildLocalSyncProject(root, git)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range src.entries {
			if e.Kind == "file" {
				names = append(names, e.Path)
			}
		}
		want := []string{".pcignore", "nested/keep.tmp", "nested/one", "visible"}
		if git {
			want = append(want, "sub/.git/HEAD")
			slices.Sort(want)
		}
		if !slices.Equal(names, want) || len(src.blobs) != 2 {
			t.Fatalf("git=%t names %v, unique %d", git, names, len(src.blobs))
		}
	}
	for _, rules := range [][]byte{[]byte("[abc]"), {0xff}, bytes.Repeat([]byte("x"), (256<<10)+1)} {
		syncTestFile(t, root, ".pcignore", rules)
		if _, err := buildLocalSyncProject(root, false); err == nil {
			t.Fatal("accepted invalid ignore rules")
		}
	}
}

func TestSyncRejectsHomeAndPrivateRoot(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	local := syncTestFile(t, home, ".ssh/project/local", []byte("synthetic"))
	for _, root := range []string{home, base, filepath.Dir(local), filepath.Join(home, ".ssh")} {
		if _, err := buildLocalSyncProject(root, false); err == nil {
			t.Fatalf("accepted unsafe root %s", root)
		}
	}
}

func TestSyncRejectsSplitSyntheticKeyMarker(t *testing.T) {
	// Synthetic marker only. It is not a certificate or key.
	root := t.TempDir()
	header := []byte("\ufeff \t-----BEGIN fixture\n")
	b := append(header, bytes.Repeat([]byte("x"), (1<<20)-len(header)-7)...)
	b = append(b, []byte("PRIVATE KEY")...)
	syncTestFile(t, root, "fixture.txt", b)
	if _, err := buildLocalSyncProject(root, false); err == nil || !strings.Contains(err.Error(), "私钥") {
		t.Fatalf("split key marker not rejected: %v", err)
	}
}

func TestSyncSourceDetectsSameSizeReplacement(t *testing.T) {
	for _, replace := range []bool{false, true} {
		root := t.TempDir()
		path := syncTestFile(t, root, "source", []byte("abcd"))
		src, err := buildLocalSyncProject(root, false)
		if err != nil {
			t.Fatal(err)
		}
		if replace {
			if err := os.Rename(path, filepath.Join(root, "old")); err != nil {
				t.Fatal(err)
			}
			syncTestFile(t, root, "source", []byte("abcd"))
		} else {
			syncTestFile(t, root, "source", []byte("efgh"))
		}
		stamp := src.files[0].info.ModTime()
		if err := os.Chtimes(path, time.Now(), stamp); err != nil {
			t.Fatal(err)
		}
		if err := verifySyncSources(src.files); err == nil {
			t.Fatalf("changed source accepted, replaced=%t", replace)
		}
	}
}

func TestSyncProjectHardLinkGroup(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("link count requires Windows or Linux")
	}
	base := t.TempDir()
	root := filepath.Join(base, "project")
	file := syncTestFile(t, root, "file.txt", []byte("alias"))
	if err := os.Link(file, filepath.Join(root, "second.txt")); err != nil {
		t.Fatal(err)
	}
	src, err := buildLocalSyncProject(root, false)
	if err != nil || len(src.files) != 2 || len(src.blobs) != 1 || src.bytes != 10 {
		t.Fatalf("internal aliases: %v files=%d unique=%d", err, len(src.files), len(src.blobs))
	}
	if err := os.Link(file, filepath.Join(base, "not-in-project")); err != nil {
		t.Fatal(err)
	}
	if err := verifySyncSources(src.files); err == nil {
		t.Fatal("link count change went undetected")
	}
	if _, err := buildLocalSyncProject(root, false); err == nil {
		t.Fatal("external hard link accepted")
	}
	if err := os.Remove(filepath.Join(base, "not-in-project")); err != nil {
		t.Fatal(err)
	}
	syncTestFile(t, root, ".pcignore", []byte("second.txt\n"))
	if _, err := buildLocalSyncProject(root, false); err == nil {
		t.Fatal("ignored hard link accepted")
	}
}
