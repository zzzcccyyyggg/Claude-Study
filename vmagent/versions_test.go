package vmagent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"wscompute/vmproto"
)

func TestDiskMetadataOnlyChange(t *testing.T) {
	base := t.TempDir()
	d := openTestDisk(t, base)
	p := filepath.Join(base, projectDir, "小项目")
	if err := os.Mkdir(p, 0700); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(p, "a")
	if err := os.WriteFile(filename, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	diskStep(t, d, request{Op: "begin"}, false)
	// Keep this path in the write set. An equal entry has no pending
	// operation and is covered by TestDiskProjectUnchangedMetadata.
	replacement := file("a", "new")
	diskStep(t, d, request{Op: "manifest", Entries: []entry{replacement}}, false)
	diskStep(t, d, request{Op: "plan"}, false)
	diskStep(t, d, request{Op: "blob", Hash: replacement.Hash, Data: []byte("new"), Final: true}, false)
	// Linux records ctime, which may still be on the tick of the initial
	// write. Establish a distinct metadata version before the single commit.
	before, err := os.Stat(filename)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1234567890, 0)
	deadline := time.Now().Add(3 * time.Second)
	for {
		if err := os.Chtimes(filename, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		after, err := os.Stat(filename)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(before, after) || before.Size() != after.Size() || before.Mode() != after.Mode() {
			t.Fatal("metadata fixture replaced or resized the file")
		}
		if !before.ModTime().Equal(after.ModTime()) && fileVersion(before).change != fileVersion(after).change {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("metadata timestamp did not advance")
		}
		time.Sleep(10 * time.Millisecond)
		stamp = stamp.Add(time.Second)
	}
	diskStep(t, d, request{Op: "commit"}, true)
	diskStep(t, d, request{Op: "abort"}, false)
	b, err := os.ReadFile(filename)
	if err != nil || string(b) != "abc" {
		t.Fatal(b, err)
	}
}
func TestLocalMarkerCannotBeReused(t *testing.T) {
	base := t.TempDir()
	d := openTestDisk(t, base)
	p := filepath.Join(base, projectDir, "小项目")
	if err := os.Mkdir(p, 0700); err != nil {
		t.Fatal(err)
	}
	marker := "-----BEGIN TEST PRIVATE KEY-----\nsynthetic marker only"
	if err := os.WriteFile(filepath.Join(p, "a"), []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	diskStep(t, d, request{Op: "begin"}, false)
	diskStep(t, d, request{Op: "manifest", Entries: []entry{file("a", marker)}}, false)
	_, err := d.Apply(request{Op: "plan", Project: "小项目", ID: strings.Repeat("1", 32)})
	var specific *vmproto.Error
	if !errors.As(err, &specific) || specific.Code != "sync_private_key" {
		t.Fatal(err)
	}
}
