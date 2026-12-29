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
	diskStep(t, d, request{Op: "manifest", Entries: []entry{file("a", "abc")}}, false)
	diskStep(t, d, request{Op: "plan"}, false)
	stamp := time.Unix(1234567890, 0)
	if err := os.Chtimes(filename, stamp, stamp); err != nil {
		t.Fatal(err)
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
