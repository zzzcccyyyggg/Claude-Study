package gate

import (
	"errors"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"syscall"
	"testing"
)

func TestSocketGroupSelection(t *testing.T) {
	for _, c := range []struct {
		name      string
		workspace string
		gid       int
		fallback  string
		want      int
		lookedUp  bool
	}{
		{"custom directory group", "ws01", 1201, "501", 1201, false},
		{"workspace group", "ws03", 3101, "402", 402, true},
		{"no directory metadata", "ws05", -1, "25", 25, true},
		{"no group entry", "ws07", 3101, "", -1, true},
		{"malformed group entry", "ws08", 3101, "bad", -1, true},
		{"test directory", "compute", 3101, "42", -1, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			called := false
			gid := selectSocketGroup(c.workspace, 3101, c.gid, func(group string) (*user.Group, error) {
				called = true
				if group != c.workspace {
					t.Fatal(group)
				}
				if c.fallback == "" {
					return nil, user.UnknownGroupError(group)
				}
				return &user.Group{Name: group, Gid: c.fallback}, nil
			})
			if gid != c.want || called != c.lookedUp {
				t.Fatalf("group %d, lookup %t", gid, called)
			}
		})
	}
}

func testSlot(t *testing.T) string {
	t.Helper()
	// Keep sockaddr_un below the Linux path limit even in nested test trees.
	dir, err := os.MkdirTemp("", "slot-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err = os.Chmod(dir, 0750); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "gate.sock")
}

func TestSocketSlots(t *testing.T) {
	root := filepath.Dir(testSlot(t))
	for _, slot := range []string{"gate.sock", "gate-2.sock", "gate-3.sock"} {
		name := filepath.Join(root, slot)
		gid, err := socketGroup(name)
		if err != nil {
			t.Fatal(err)
		}
		l, err := listenSock(name, gid)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		st, err := os.Lstat(name)
		if err != nil || !os.SameFile(l.inode, st) || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0660 {
			t.Fatal(slot, err, st)
		}
		if other, err := listenSock(name, gid); err == nil {
			other.Close()
			t.Fatal("replaced active listener")
		}
		client, err := net.Dial("unix", name)
		if err != nil {
			t.Fatal(err)
		}
		client.Close()
		if err = l.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err = os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		lock, err := os.Lstat(name + ".lock")
		if err != nil || !lock.Mode().IsRegular() || lock.Mode().Perm() != 0600 {
			t.Fatal(err, lock)
		}
		next, err := listenSock(name, gid)
		if err != nil {
			t.Fatal(err)
		}
		if err = next.Close(); err != nil {
			t.Fatal(err)
		}
		same, err := os.Lstat(name + ".lock")
		if err != nil || !os.SameFile(same, lock) {
			t.Fatal("changed slot lock")
		}
	}
}

func TestSocketOldClosePreservesNewListener(t *testing.T) {
	name := testSlot(t)
	l, err := listenSock(name, -1)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(name); err != nil {
		t.Fatal(err)
	}
	next, err := listenSock(name, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	if current, err := os.Lstat(name); err != nil || !os.SameFile(current, next.inode) {
		t.Fatal(err)
	}
}

func TestSocketSlotLock(t *testing.T) {
	name := testSlot(t)
	unlock, err := gateFileLock(name)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(name+".lock", os.O_RDWR, 0)
	if err != nil {
		unlock()
		t.Fatal(err)
	}
	defer f.Close()
	try := func() error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) }
	err = try()
	unlock()
	if !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatal("lock not held", err)
	}
	if err = try(); err != nil {
		t.Fatal(err)
	}
}

func TestSocketLockValidation(t *testing.T) {
	for _, kind := range []string{"symlink", "hardlink", "shared", "directory"} {
		t.Run(kind, func(t *testing.T) {
			name := testSlot(t)
			path, original := name+".lock", name+".other"
			if err := os.WriteFile(original, []byte("untouched"), 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			switch kind {
			case "symlink":
				err = os.Symlink(original, path)
			case "hardlink":
				err = os.Link(original, path)
			case "shared":
				if err = os.WriteFile(path, nil, 0600); err == nil {
					err = os.Chmod(path, 0644)
				}
			case "directory":
				err = os.Mkdir(path, 0700)
			}
			if err != nil {
				t.Fatal(err)
			}
			if l, e := listenSock(name, -1); e == nil {
				l.Close()
				t.Fatal("unexpected listener")
			}
			if data, e := os.ReadFile(original); e != nil || string(data) != "untouched" {
				t.Fatal(e, string(data))
			}
			if _, e := os.Lstat(name); !os.IsNotExist(e) {
				t.Fatal(e)
			}
		})
	}
}

func TestSocketRefusesUnexpectedPath(t *testing.T) {
	name := testSlot(t)
	if err := os.WriteFile(name, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	if l, err := listenSock(name, -1); err == nil {
		l.Close()
		t.Fatal("replaced file")
	}
	if data, e := os.ReadFile(name); e != nil || string(data) != "untouched" {
		t.Fatal(e, string(data))
	}
	if err := os.Chmod(filepath.Dir(name), 0770); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{name, "gate.sock", filepath.Dir(name) + "/../gate.sock"} {
		if _, err := socketGroup(path); err == nil {
			t.Fatal("unexpected directory accepted", path)
		}
	}
}
