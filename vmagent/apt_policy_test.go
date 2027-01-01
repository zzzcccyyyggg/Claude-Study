package vmagent

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestAPTPolicyCapturedBytes(t *testing.T) {
	const dir = "/run/wscompute/apt-policy-1234567890"
	p, err := RenderAPTPolicy(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p.Directory != dir || p.ConfigPath != dir+"/apt.conf" || p.SourcesPath != dir+"/debian.sources" || p.EmptyDir != dir+"/empty" {
		t.Fatalf("incorrect guest paths: %+v", p)
	}
	// The first two digests are from the installed ELF's read-only data.
	// The third includes the four dynamic directives for the fixed path above.
	for _, tc := range []struct {
		label, data string
		size        int
		sha         string
	}{
		{"0x86dcad", p.Sources, 308, "8abf8cc4e1dae5c6bde55fd1b15691d48c80073c263707b13d3528a3b5b542dc"},
		{"0x86dde1", BuildToolProxyFiles().APTConfig, 696, "db39258b2d2d868e800742210ce0af253fc1a5a91bca029b56133b533f270e8a"},
		{"apt.conf", p.Config, 975, "84aac4042278d6de7de92365005cfc36074ff79a1ddd080a3b35f2bcc518acab"},
	} {
		got := fmt.Sprintf("%x", sha256.Sum256([]byte(tc.data)))
		if len(tc.data) != tc.size || got != tc.sha {
			t.Errorf("%s: got %d bytes, sha256 %s", tc.label, len(tc.data), got)
		}
	}
	want := []string{
		"APT_CONFIG=" + dir + "/apt.conf",
		"PATH=/usr/sbin:/usr/bin:/sbin:/bin",
		"HOME=/root", "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive",
	}
	if !slices.Equal(p.Env, want) {
		t.Fatalf("unexpected APT environment: %q", p.Env)
	}
	p.Env[0] = "changed"
	again, err := RenderAPTPolicy(dir)
	if err != nil || !slices.Equal(again.Env, want) {
		t.Fatalf("shared environment: %q, %v", again.Env, err)
	}
}

func TestAPTPolicyPathHandling(t *testing.T) {
	for _, dir := range []string{
		"", "/", "apt-policy-1", "/run/.wscompute-setup-1", "/run/apt-policy-",
		"/run/../apt-policy-1", "/run//apt-policy-1", "/run/apt-policy-1/",
		"/run/apt-policy-\n1", "/run/apt-policy-\x001", "/run/apt-policy-\xff",
	} {
		if _, err := RenderAPTPolicy(dir); err == nil {
			t.Errorf("accepted invalid policy directory %q", dir)
		}
	}
	p, err := RenderAPTPolicy(`/run/测试 "A"/apt-policy-42`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Config, `Dir::Etc::sourcelist "/run/测试 \"A\"/apt-policy-42/debian.sources";`) ||
		strings.Count(p.Config, `"/run/测试 \"A\"/apt-policy-42/empty";`) != 3 {
		t.Fatalf("unexpected path quoting: %s", p.Config)
	}
}

func aptTestRoot(t *testing.T) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

func TestAPTPolicyLifecycle(t *testing.T) {
	root := aptTestRoot(t)
	before := os.Environ()
	p, cleanup, err := PrepareAPTPolicy(root)
	if err != nil {
		t.Fatal(err)
	}
	name := path.Base(p.Directory)
	if _, err := strconv.ParseUint(strings.TrimPrefix(name, "apt-policy-"), 10, 32); err != nil ||
		p.Directory != "/run/wscompute/"+name || p.Env[0] != "APT_CONFIG="+p.ConfigPath {
		t.Fatalf("unexpected directory or environment: %+v", p)
	}
	for _, item := range []struct {
		leaf, want string
		mode       os.FileMode
	}{
		{"", "", os.ModeDir | 0755}, {"empty", "", os.ModeDir | 0755},
		{"debian.sources", p.Sources, 0644}, {"apt.conf", p.Config, 0644},
	} {
		rel := filepath.Join(name, item.leaf)
		info, err := root.Lstat(rel)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Type() != item.mode.Type() || runtime.GOOS != "windows" && info.Mode().Perm() != item.mode.Perm() {
			t.Errorf("%s: mode %v, want %v", rel, info.Mode(), item.mode)
		}
		if !info.IsDir() {
			got, err := root.ReadFile(rel)
			if err != nil || string(got) != item.want {
				t.Errorf("wrong contents in %s: %v", rel, err)
			}
		}
	}
	entries, err := os.ReadDir(filepath.Join(root.Name(), name, "empty"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("non-empty fragment directory: %v, %v", entries, err)
	}
	other, removeOther, err := PrepareAPTPolicy(root)
	if err != nil || p.Directory == other.Directory {
		t.Fatalf("policies did not receive independent directories: %v", err)
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Lstat(name); !os.IsNotExist(err) {
		t.Fatalf("cleanup left policy behind: %v", err)
	}
	if _, err := root.Lstat(path.Base(other.Directory)); err != nil {
		t.Fatalf("cleanup disturbed second policy: %v", err)
	}
	if err := root.Mkdir(name, 0700); err != nil {
		t.Fatal(err)
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Lstat(name); err != nil {
		t.Fatalf("repeated cleanup removed a new directory: %v", err)
	}
	if err := removeOther(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(before, os.Environ()) {
		t.Fatal("changed process environment")
	}
}

func TestAPTPolicyWriteFailureRollsBack(t *testing.T) {
	root := aptTestRoot(t)
	_, cleanup, err := prepareAPTPolicy(root, func(dir *os.Root, p APTPolicy) error {
		if err := dir.WriteFile("apt.conf", []byte("occupied"), 0600); err != nil {
			t.Fatal(err)
		}
		err := writeAPTPolicy(dir, p)
		if got, e := dir.ReadFile("apt.conf"); e != nil || string(got) != "occupied" {
			t.Fatalf("overwrote existing configuration: %v", e)
		}
		if got, e := dir.ReadFile("debian.sources"); e != nil || string(got) != p.Sources {
			t.Fatalf("sources were not written before apt.conf: %v", e)
		}
		if _, e := dir.Lstat("empty"); e != nil {
			t.Fatalf("empty directory missing before apt.conf: %v", e)
		}
		return err
	})
	if !errors.Is(err, os.ErrExist) || cleanup != nil {
		t.Fatalf("unexpected failure: %v", err)
	}
	entries, err := os.ReadDir(root.Name())
	if err != nil || len(entries) != 0 {
		t.Fatalf("partial policy leaked: %v, %v", entries, err)
	}
}

func TestAPTPolicyCleanupRejectsReplacement(t *testing.T) {
	root := aptTestRoot(t)
	p, cleanup, err := PrepareAPTPolicy(root)
	if err != nil {
		t.Fatal(err)
	}
	name := path.Base(p.Directory)
	if err := root.Rename(name, "moved"); err != nil {
		t.Fatal(err)
	}
	if err := root.Mkdir(name, 0700); err != nil {
		t.Fatal(err)
	}
	if cleanup() == nil {
		t.Fatal("accepted a replacement directory")
	}
	for _, entry := range []string{name, "moved"} {
		if _, err := root.Lstat(entry); err != nil {
			t.Fatalf("unexpected removal of %s: %v", entry, err)
		}
	}
}

func TestAPTPolicyInvalidRoot(t *testing.T) {
	t.Chdir(t.TempDir())
	relative, err := os.OpenRoot(".")
	if err != nil {
		t.Fatal(err)
	}
	defer relative.Close()
	closed := aptTestRoot(t)
	closed.Close()
	bad := []*os.Root{nil, relative, closed}
	if runtime.GOOS != "windows" {
		shared := aptTestRoot(t)
		if err := shared.Chmod(".", 0770); err != nil {
			t.Fatal(err)
		}
		bad = append(bad, shared)
	}
	for _, root := range bad {
		if _, cleanup, err := PrepareAPTPolicy(root); err == nil || cleanup != nil {
			t.Fatalf("invalid root accepted: %v", root)
		}
	}
}
