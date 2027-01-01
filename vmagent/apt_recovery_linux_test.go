package vmagent

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The hyphenated suffix is a private temporary basename in the original.
const (
	aptEarly = "root-apt-00000000000000000042-.root-apt-873"
	aptLate  = "root-apt-00000000000000000043-.root-apt-127"
)

func aptRecoveryFixture(t *testing.T) (*os.Root, *os.Root) {
	t.Helper()
	guest := aptTestRoot(t)
	if err := guest.Chmod(".", 0700); err != nil {
		t.Fatal(err)
	}
	if err := guest.Mkdir("home", 0700); err != nil {
		t.Fatal(err)
	}
	got, err := RecoverOfflineAPT(t.Context(), guest)
	if err != nil {
		t.Fatal(err)
	}
	checkAPTJSON(t, got, "{}")
	records, err := guest.OpenRoot("home/" + aptRecordDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { records.Close() })
	if lock, err := records.Lstat("lock"); err != nil || lock.Mode().Perm() != 0600 || !aptPrivateFile(lock) {
		t.Fatal("wrong lock", err)
	}
	if _, err := records.Lstat(aptRecordFile); !os.IsNotExist(err) {
		t.Fatal("created a state without an event")
	}
	return guest, records
}

func putAPTRecord(t *testing.T, root *os.Root, name, text string) {
	t.Helper()
	if err := root.WriteFile(name, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func checkAPTRecord(t *testing.T, root *os.Root, name, want string) {
	t.Helper()
	raw, info, err := readAPTRecord(root, name)
	if err != nil || string(raw) != want || info.Mode().Perm() != 0600 {
		t.Fatalf("unexpected record %s (%d bytes): %v", name, len(raw), err)
	}
}

func TestAPTRecoveryReopen(t *testing.T) {
	guest, records := aptRecoveryFixture(t)
	putAPTRecord(t, records, aptRecordFile, aptRecoveryStart)
	putAPTRecord(t, records, ".root-apt-123", "unpublished")
	putAPTRecord(t, records, aptLate, aptRecoveryNext)
	putAPTRecord(t, records, aptEarly, aptRecoveryFirst)
	state, err := RecoverOfflineAPT(t.Context(), guest)
	if err != nil {
		t.Fatal(err)
	}
	checkAPTJSON(t, state, aptRecoveryEnd)
	checkAPTRecord(t, records, aptRecordFile, aptRecoveryEnd+"\n")
	checkAPTRecord(t, records, ".root-apt-123", "unpublished")
	entries, err := fs.ReadDir(records.FS(), ".")
	if err != nil || len(entries) != 3 {
		t.Fatal("leftover events or staging files", entries, err)
	}
	before, err := records.Stat(aptRecordFile)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := os.OpenRoot(guest.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	again, err := RecoverOfflineAPT(t.Context(), fresh)
	if err != nil || !aptFileUnchanged(records, aptRecordFile, before) {
		t.Fatal("reopen rewrote state", err)
	}
	checkAPTJSON(t, again, aptRecoveryEnd)
}

func TestAPTRecoveryRetry(t *testing.T) {
	guest, records := aptRecoveryFixture(t)
	putAPTRecord(t, records, aptRecordFile, aptRecoveryStart)
	putAPTRecord(t, records, aptEarly, aptRecoveryFirst)
	const bad = `{"Add":["zip"],"Remove":["/bad"]}`
	putAPTRecord(t, records, aptLate, bad)
	if _, err := RecoverOfflineAPT(t.Context(), guest); err == nil {
		t.Fatal("accepted malformed owner event")
	}
	checkAPTRecord(t, records, aptRecordFile, aptRecoveryMid+"\n")
	checkAPTRecord(t, records, aptLate, bad)
	if _, err := records.Lstat(aptEarly); !os.IsNotExist(err) {
		t.Fatal("did not retire saved event")
	}
	// The state was committed but the event was not unlinked before a
	// simulated restart. Reapplying the early event must remain harmless.
	putAPTRecord(t, records, aptEarly, aptRecoveryFirst)
	putAPTRecord(t, records, aptLate, aptRecoveryNext)
	state, err := RecoverOfflineAPT(t.Context(), guest)
	if err != nil {
		t.Fatal(err)
	}
	checkAPTJSON(t, state, aptRecoveryEnd)
}

func TestAPTRecoverySaveFailure(t *testing.T) {
	guest, records := aptRecoveryFixture(t)
	// A valid input at the read ceiling expands after merging an event.
	// This forces a save failure even in a test run with elevated UID.
	// Keep an unrelated failure. Otherwise removing jq would also clear
	// Reason and the merged state would no longer exceed the ceiling.
	const start = `{"failed":["zip"],"reason":"`
	before := start + strings.Repeat("x", maxToolFile-len(start)-2) + `"}`
	putAPTRecord(t, records, aptRecordFile, before)
	putAPTRecord(t, records, aptEarly, aptRecoveryFirst)
	if _, err := RecoverOfflineAPT(t.Context(), guest); !errors.Is(err, errAPTRecord) {
		t.Fatal("unexpected save result", err)
	}
	checkAPTRecord(t, records, aptRecordFile, before)
	checkAPTRecord(t, records, aptEarly, aptRecoveryFirst)
	putAPTRecord(t, records, aptRecordFile, aptRecoveryStart)
	if _, err := RecoverOfflineAPT(t.Context(), guest); err != nil {
		t.Fatal(err)
	}
	checkAPTRecord(t, records, aptRecordFile, aptRecoveryMid+"\n")
}

func TestAPTRecoveryRejectsUnsafeFiles(t *testing.T) {
	for _, kind := range []string{"home-link", "dir-link", "dir-mode", "lock-link", "lock-hardlink",
		"state-link", "state-mode", "event-hardlink", "event-link", "event-fifo", "invalid-state"} {
		t.Run(kind, func(t *testing.T) {
			guest, records := aptRecoveryFixture(t)
			putAPTRecord(t, records, aptRecordFile, aptRecoveryStart)
			putAPTRecord(t, records, aptEarly, aptRecoveryFirst)
			putAPTRecord(t, records, "unrelated", aptRecoveryNext)
			must := func(err error) {
				if err != nil {
					t.Fatal(err)
				}
			}
			switch kind {
			case "home-link", "dir-link":
				name := "home"
				if kind == "dir-link" {
					name += "/" + aptRecordDir
				}
				must(guest.Rename(name, name+"-real"))
				must(guest.Symlink(filepath.Base(name)+"-real", name))
			case "dir-mode":
				must(records.Chmod(".", 0755))
			case "lock-link", "lock-hardlink", "state-link", "event-link", "event-hardlink":
				leaf := map[string]string{"lock": "lock", "state": aptRecordFile, "event": aptEarly}[strings.Split(kind, "-")[0]]
				must(records.Remove(leaf))
				if strings.HasSuffix(kind, "-hardlink") {
					must(records.Link("unrelated", leaf))
				} else {
					must(records.Symlink("unrelated", leaf))
				}
			case "state-mode":
				must(records.Chmod(aptRecordFile, 0644))
			case "event-fifo":
				must(records.Remove(aptEarly))
				must(syscall.Mkfifo(filepath.Join(records.Name(), aptEarly), 0600))
			case "invalid-state":
				putAPTRecord(t, records, aptRecordFile, `{"pending":["-broken"]}`)
			}
			if _, err := RecoverOfflineAPT(t.Context(), guest); err == nil {
				t.Fatalf("accepted %s", kind)
			}
			other, err := records.ReadFile("unrelated")
			if err != nil || string(other) != aptRecoveryNext {
				t.Fatal("changed unrelated file", err)
			}
			if _, err := records.Lstat(aptEarly); err != nil {
				t.Fatal("lost rejected event", err)
			}
		})
	}
}

func TestAPTRecoveryProcessLock(t *testing.T) {
	// A second test process holds the inherited private lock descriptor.
	// It never opens a path, invokes a shell or runs package commands.
	if os.Getenv("WSCOMPUTE_APT_LOCK_TEST") == "1" {
		if err := syscall.Flock(3, syscall.LOCK_EX); err != nil {
			t.Fatal(err)
		}
		if _, err := syscall.Write(4, []byte{1}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		return
	}
	guest, records := aptRecoveryFixture(t)
	putAPTRecord(t, records, aptEarly, aptRecoveryFirst)
	file, err := records.OpenFile("lock", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	ready, signal, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer ready.Close()
	defer signal.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestAPTRecoveryProcessLock$")
	cmd.Env = []string{"WSCOMPUTE_APT_LOCK_TEST=1", "GOMAXPROCS=1"}
	cmd.ExtraFiles = []*os.File{file, signal}
	release, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	file.Close()
	signal.Close()
	var b [1]byte
	_, readyErr := io.ReadFull(ready, b[:])
	wait, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	_, lockErr := RecoverOfflineAPT(wait, guest)
	stop()
	release.Close()
	if err := cmd.Wait(); err != nil || readyErr != nil || b[0] != 1 || !errors.Is(lockErr, context.DeadlineExceeded) {
		t.Fatal("failed cross-process exclusion", err, readyErr, lockErr)
	}
	checkAPTRecord(t, records, aptEarly, aptRecoveryFirst)
	if _, err := records.Lstat(aptRecordFile); !os.IsNotExist(err) {
		t.Fatal("created a state while locked")
	}
	state, err := RecoverOfflineAPT(t.Context(), guest)
	if err != nil {
		t.Fatal(err)
	}
	checkAPTJSON(t, state, `{"packages":["cmake","tree"]}`)
}
