//go:build linux && (amd64 || arm64)

package vmagent

import (
	"context"
	"errors"
	"net/http"
	"os"
	"runtime"
	"testing"
	"time"

	"wscompute/vmproto"
)

func TestToolArchiveAtomicPublish(t *testing.T) {
	root := aptTestRoot(t)
	for _, name := range []string{"stage", "installed"} {
		if err := root.Mkdir(name, 0700); err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile(name+"/value", []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	old, err := root.Open("installed/value")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	verify := func(name, want string) {
		t.Helper()
		b, e := root.ReadFile(name + "/value")
		if e != nil || string(b) != want {
			t.Fatalf("%s: %q %v", name, b, e)
		}
	}
	for _, invalid := range []string{".", "..", "../stage", "/stage", "stage/", "a\\b", "a\x00b", "installed"} {
		if ok, e := atomicToolPublish(root, invalid, "installed", true); !ok || !errors.Is(e, os.ErrInvalid) {
			t.Fatalf("bad name %q: %v", invalid, e)
		}
	}
	if ok, e := atomicToolPublish(root, "stage", "installed", false); !ok || !errors.Is(e, os.ErrExist) {
		t.Fatalf("first install overwrote existing target: %v", e)
	}
	if ok, e := atomicToolPublish(root, "stage", "missing", true); !ok || !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("upgrade without a target: %v", e)
	}
	verify("stage", "stage")
	verify("installed", "installed")
	if ok, e := atomicToolPublish(root, "stage", "installed", true); !ok || e != nil {
		t.Fatalf("upgrade failed: %v", e)
	}
	verify("installed", "stage")
	if _, e := root.Lstat("stage"); !os.IsNotExist(e) {
		t.Fatal("retired installation not removed", e)
	}
	// A process which already opened the original executable may finish.
	buf := make([]byte, len("installed"))
	if _, e := old.Read(buf); e != nil || string(buf) != "installed" {
		t.Fatal("open descriptor changed", string(buf), e)
	}
}

func TestToolArchiveLockedInstall(t *testing.T) {
	pins, err := vmproto.Catalog(runtime.GOARCH)
	if err != nil || len(pins) == 0 {
		t.Fatal(err)
	}
	root := aptTestRoot(t)
	if err = root.Mkdir("tools", 0700); err != nil {
		t.Fatal(err)
	}
	tools, err := root.OpenRoot("tools")
	if err != nil {
		t.Fatal(err)
	}
	defer tools.Close()
	release, err := lockArchiveTools(t.Context(), tools)
	if err != nil {
		t.Fatal(err)
	}
	runner := NewLinuxToolchainRunner()
	calls := 0
	runner.HTTP.Transport = toolTestTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("fake download")
	})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	err = runner.InstallArchive(ctx, root, pins[0])
	release()
	if !errors.Is(err, context.DeadlineExceeded) || calls != 0 {
		t.Fatal(err, calls)
	}
	if e := runner.InstallArchive(t.Context(), root, pins[0]); e == nil || calls != 1 {
		t.Fatal(e, calls)
	}
	if e := root.Rename("tools", "indirect"); e != nil {
		t.Fatal(e)
	}
	if e := root.Symlink("indirect", "tools"); e != nil {
		t.Fatal(e)
	}
	if e := runner.InstallArchive(t.Context(), root, pins[0]); e == nil || calls != 1 {
		t.Fatal("followed a linked parent", e, calls)
	}
}
