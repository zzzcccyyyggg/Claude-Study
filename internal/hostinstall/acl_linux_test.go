package hostinstall

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestSharedACLFormat(t *testing.T) {
	// Linux ACL v2. UID 1101 = 0x044d, UID 2101 = 0x0835.
	for _, tc := range []struct {
		dir  bool
		want string
	}{
		{true, "02000000" +
			"01000700ffffffff" + "020007004d040000" + "0200070035080000" +
			"04000000ffffffff" + "10000700ffffffff" + "20000000ffffffff"},
		{false, "02000000" +
			"01000600ffffffff" + "020006004d040000" + "0200060035080000" +
			"04000000ffffffff" + "10000600ffffffff" + "20000000ffffffff"},
	} {
		for _, ids := range [][2]int{{1101, 2101}, {2101, 1101}} {
			got, err := sharedACL(ids[0], ids[1], tc.dir)
			if err != nil || hex.EncodeToString(got) != tc.want {
				t.Fatalf("directory=%v ids=%v: %x, %v", tc.dir, ids, got, err)
			}
		}
	}
}

func TestSharedACLRejectUIDs(t *testing.T) {
	bad := [][2]int{{0, 2101}, {999, 2101}, {1101, -1}, {1101, 0}, {1101, 999}, {1101, 1101}}
	for _, n := range []int64{0xffffffff, 0x100000000, 0x10000044d} {
		if int64(int(n)) == n {
			bad = append(bad, [2]int{int(n), 2101}, [2]int{1101, int(n)})
		}
	}
	for _, ids := range bad {
		if raw, err := sharedACL(ids[0], ids[1], true); err == nil || raw != nil {
			t.Errorf("accepted %v", ids)
		}
	}
}

// All paths are disposable fixtures. A privileged guest can use synthetic
// ownership without creating user accounts or changing its effective UID.
func aclStage(t *testing.T) (string, string, int, int) {
	t.Helper()
	owner, peer := os.Geteuid(), 2101
	if owner == 0 {
		owner = 1101
	}
	if owner == peer {
		peer++
	}
	dir := filepath.Join(t.TempDir(), "data")
	file := filepath.Join(dir, "example.txt")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("one"), 0600); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		for _, path := range []string{file, dir} {
			if err := os.Chown(path, owner, owner); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir, file, owner, peer
}

func requireACLMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != mode {
		t.Fatalf("%s: expected %o, got %v (%v)", path, mode, info, err)
	}
}

func requireACLBytes(t *testing.T, path, name string, want []byte) {
	t.Helper()
	raw := make([]byte, 256)
	n, err := syscall.Getxattr(path, name, raw)
	if err != nil || !bytes.Equal(raw[:n], want) {
		t.Fatalf("%s %s: got %d bytes, %v", path, name, n, err)
	}
}

func TestSharedACLKernelInheritance(t *testing.T) {
	dir, file, owner, peer := aclStage(t)
	for _, path := range []string{file, dir} {
		isDir := path == dir
		if err := setSharedACL(path, owner, peer, isDir); err != nil {
			t.Fatal(err)
		}
		if err := checkSharedACL(path, owner, peer, isDir); err != nil {
			t.Fatal(err)
		}
		if err := setSharedACL(path, owner, peer, isDir); err == nil {
			t.Fatal("already shared target accepted as private")
		}
	}
	requireACLMode(t, file, 0660)
	requireACLMode(t, dir, 0770)
	raw, _ := sharedACL(owner, peer, false)
	requireACLBytes(t, file, aclAccess, raw)
	if _, err := syscall.Getxattr(file, aclDefault, nil); err != syscall.ENODATA {
		t.Fatalf("unexpected default ACL on file: %v", err)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "one" {
		t.Fatal("ACL write changed file data", err)
	}

	child := filepath.Join(dir, "nested")
	if err := os.Mkdir(child, 0777); err != nil {
		t.Fatal(err)
	}
	requireACLMode(t, child, 0770)
	inherited, _ := sharedACL(owner, peer, true)
	requireACLBytes(t, child, aclAccess, inherited)
	requireACLBytes(t, child, aclDefault, inherited)
	leaf := filepath.Join(child, "new.txt")
	if err := os.WriteFile(leaf, []byte("two"), 0666); err != nil {
		t.Fatal(err)
	}
	requireACLMode(t, leaf, 0660)
	// For files created by other programs, the kernel clips the owner and
	// mask permissions to 0666. The inherited named entries remain rwx.
	inherited[6], inherited[38] = 6, 6
	requireACLBytes(t, leaf, aclAccess, inherited)
}

func TestSharedACLRejectUnsafeTargets(t *testing.T) {
	dir, file, owner, peer := aclStage(t)
	link := filepath.Join(dir, "link")
	alias := dir + "-link"
	fifo := filepath.Join(dir, "pipe")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []struct {
		path string
		dir  bool
	}{
		{dir, false}, {file, true}, {link, false}, {alias, true},
		{filepath.Join(alias, "example.txt"), false}, {fifo, false},
		{"data", true}, {"/", true}, {dir + "/.", true}, {dir + "/../data", true},
	} {
		if err := setSharedACL(target.path, owner, peer, target.dir); err == nil {
			t.Errorf("accepted %q", target.path)
		}
	}
	if err := setSharedACL(file, peer, owner, false); err == nil {
		t.Fatal("accepted wrong owner")
	}
	if err := os.Link(file, file+".other"); err != nil {
		t.Fatal(err)
	}
	if err := setSharedACL(file, owner, peer, false); err == nil {
		t.Fatal("accepted hard link")
	}
	requireACLMode(t, dir, 0700)
	requireACLMode(t, file, 0600)
}

func TestSharedACLVerifyIdentityAndDefault(t *testing.T) {
	dir, file, owner, peer := aclStage(t)
	if err := os.Chmod(file, 0660); err != nil {
		t.Fatal(err)
	}
	if err := checkSharedACL(file, owner, peer, false); err == nil {
		t.Fatal("accepted mode without named users")
	}
	if err := setSharedACL(dir, owner, peer, true); err != nil {
		t.Fatal(err)
	}
	if err := checkSharedACL(dir, peer, owner, true); err == nil {
		t.Fatal("accepted wrong owner with the same named entries")
	}
	wrong := 3101
	if wrong == owner {
		wrong++
	}
	if err := checkSharedACL(dir, owner, wrong, true); err == nil {
		t.Fatal("accepted another file user")
	}
	if err := syscall.Removexattr(dir, aclDefault); err != nil {
		t.Fatal(err)
	}
	requireACLMode(t, dir, 0770)
	if err := checkSharedACL(dir, owner, peer, true); err == nil {
		t.Fatal("accepted missing default ACL")
	}
}

func TestSharedACLPinnedFile(t *testing.T) {
	_, file, owner, peer := aclStage(t)
	if err := setSharedACL(file, owner, peer, false); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Rename(file, file+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkSharedFDACL(int(f.Fd()), owner, peer, false); err != nil {
		t.Fatal("lost pinned file", err)
	}
	if err := checkSharedACL(file, owner, peer, false); err == nil {
		t.Fatal("accepted private replacement")
	}
}

func TestSharedACLPrivateChecks(t *testing.T) {
	dir, file, owner, peer := aclStage(t)
	for _, path := range []string{dir, file} {
		isDir := path == dir
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		fd := int(f.Fd())
		if err := checkPrivateACL(fd, isDir); err != nil {
			t.Fatalf("fresh target: %v", err)
		}
		if isDir {
			raw, _ := sharedACL(owner, peer, true)
			if err := syscall.Setxattr(path, aclDefault, raw, 0); err != nil {
				t.Fatal(err)
			}
			requireACLMode(t, path, 0700)
		} else {
			if err := setSharedACL(path, owner, peer, false); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0600); err != nil {
				t.Fatal(err)
			}
			requireACLMode(t, path, 0600)
		}
		if err := checkPrivateACL(fd, isDir); err == nil {
			t.Fatal("accepted extra ACL under private mode")
		}
	}
	if err := checkPrivateACL(-1, false); err == nil {
		t.Fatal("accepted invalid descriptor")
	}
}
