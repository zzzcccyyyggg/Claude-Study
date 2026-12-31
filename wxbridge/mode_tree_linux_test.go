package wxbridge

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestModeTreeLinuxLinksAndPipes(t *testing.T) {
	mt, root, request, area := newModeTree(t)
	if err := mt.Request("ws02", "manual", 17); err != nil {
		t.Fatal(err)
	}
	if err := mt.SaveSequence("custom", 9); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(request); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "external")
	if err := os.WriteFile(outside, []byte(`{"mode":"manual","seq":42}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, request); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := mt.ReadRequest("ws02"); ok || mt.Request("ws02", "auto", 91) == nil {
		t.Fatal("followed control link")
	}
	if err := os.Symlink(area, filepath.Join(root, "home", "other")); err != nil {
		t.Fatal(err)
	}
	if _, _, _, e := mt.State("other"); e == nil || mt.SetPause("other", true) == nil || mt.Publish("other", []byte("{}")) == nil {
		t.Fatal("walked linked user directory")
	}
	pause := filepath.Join(area, "pause")
	if err := syscall.Mkfifo(pause, 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := mt.Pause("custom"); e == nil || mt.SetPause("custom", true) == nil || mt.SetPause("custom", false) == nil {
		t.Fatal("accepted fifo")
	}
	if err := os.Remove(pause); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, pause); err != nil {
		t.Fatal(err)
	}
	if _, e := mt.Pause("custom"); e == nil || mt.SetPause("custom", false) == nil || mt.Reset("ws02", "custom") == nil {
		t.Fatal("accepted pause link")
	}
	if raw, err := os.ReadFile(outside); err != nil || string(raw) != `{"mode":"manual","seq":42}` {
		t.Fatal("changed external file")
	}
}

func TestModeTreeLinuxReplacedRoots(t *testing.T) {
	for _, leaf := range []string{".", "home"} {
		mt, root, _, _ := newModeTree(t)
		base := filepath.Join(root, leaf)
		if err := os.Rename(base, base+"-previous"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(base, 0700); err != nil {
			t.Fatal(err)
		}
		if mt.Current() || mt.Request("ws02", "manual", 8) == nil || mt.Publish("custom", []byte("{}")) == nil || mt.SaveSequence("custom", 8) == nil || mt.SetPause("custom", true) == nil {
			t.Fatal("used replaced tree", leaf)
		}
	}
}
