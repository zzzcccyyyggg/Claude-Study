package hostinstall

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func imageFixture(t *testing.T) (*Plan, string) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root inside an isolated Linux guest")
	}
	p := &Plan{Entries: []Entry{
		{Path: "data", Kind: "dir", Mode: "0770", UID: 1101, GID: 1101, SharedWith: 2101},
		{Path: "data/item", Kind: "file", Mode: "0660", UID: 1101, GID: 1101, SharedWith: 2101, data: []byte("example")},
		{Path: "state", Kind: "file", Mode: "0640", UID: 0, GID: 6100, data: []byte("private")},
	}}
	return p, filepath.Join(t.TempDir(), "image")
}

func TestHostInstallFresh(t *testing.T) {
	p, dest := imageFixture(t)
	if err := p.Install(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	if err := p.Verify(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	if err := p.Install(t.Context(), dest); !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
	if err := p.Verify(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
}

func TestHostInstallRemove(t *testing.T) {
	p, dest := imageFixture(t)
	if err := p.Install(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.Remove(cancelled, dest); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled remove returned %v", err)
	}
	if _, err := os.Lstat(dest); err != nil {
		t.Fatalf("cancelled remove changed image: %v", err)
	}
	if err := p.Remove(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dest); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("image remains: %v", err)
	}
	if err := p.Remove(t.Context(), dest); err == nil {
		t.Fatal("missing image accepted")
	}
}

func TestRemoveEntriesCancellationLeavesQuarantine(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entries := []Entry{{Path: "a", Kind: "file"}, {Path: "b", Kind: "file"}}
	calls := 0
	err := removeEntries(ctx, "/quarantine", entries, func(name string) error {
		calls++
		if calls == 1 {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("cancellation did not stop quarantine deletion: err=%v calls=%d", err, calls)
	}
}

func TestHostInstallResumeRemove(t *testing.T) {
	p, dest := imageFixture(t)
	if err := p.Install(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	quarantine := filepath.Join(filepath.Dir(dest), ".station-remove-test")
	if err := os.Rename(dest, quarantine); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(quarantine, "unexpected"), []byte("drift"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.ResumeRemove(t.Context(), quarantine); err == nil {
		t.Fatal("resume accepted a changed quarantine")
	}
	if _, err := os.Lstat(quarantine); err != nil {
		t.Fatalf("failed resume did not preserve quarantine: %v", err)
	}
	if err := os.Remove(filepath.Join(quarantine, "unexpected")); err != nil {
		t.Fatal(err)
	}
	if err := p.ResumeRemove(t.Context(), quarantine); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(quarantine); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("quarantine remains after retry: %v", err)
	}
	if err := p.ResumeRemove(t.Context(), filepath.Join(filepath.Dir(dest), "other")); !errors.Is(err, errLayout) {
		t.Fatalf("accepted an unrecognized quarantine: %v", err)
	}
}

func TestHostInstallRemoveRefusesDrift(t *testing.T) {
	p, dest := imageFixture(t)
	if err := p.Install(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "state"), []byte("changed"), 0640); err != nil {
		t.Fatal(err)
	}
	if err := p.Remove(t.Context(), dest); err == nil {
		t.Fatal("changed image removed")
	}
	if _, err := os.Lstat(dest); err != nil {
		t.Fatal("changed image disappeared", err)
	}
}

func TestHostInstallRepairPermissions(t *testing.T) {
	p, dest := imageFixture(t)
	if err := p.Install(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	// Simulate an operator changing ownership, mode and both kinds of ACL.
	if err := os.Chown(filepath.Join(dest, "state"), 1101, 6100); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dest, "state"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Setxattr(filepath.Join(dest, "state"), aclAccess, []byte("unexpected"), 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dest, 0700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Removexattr(filepath.Join(dest, "data"), aclDefault); err != nil {
		t.Fatal(err)
	}
	if err := p.Verify(t.Context(), dest); err == nil {
		t.Fatal("permission drift accepted before repair")
	}
	if err := p.RepairPermissions(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	if err := p.Verify(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
}

func TestHostInstallRepairRefusesContentDrift(t *testing.T) {
	p, dest := imageFixture(t)
	if err := p.Install(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dest, "state")
	if err := os.WriteFile(state, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.RepairPermissions(t.Context(), dest); err == nil {
		t.Fatal("changed content repaired")
	}
	info, err := os.Stat(state)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("content rejection changed mode to %o", info.Mode().Perm())
	}
}

func cloneHostInstallPlan(p *Plan) *Plan {
	q := *p
	q.Entries = make([]Entry, len(p.Entries))
	for i, e := range p.Entries {
		q.Entries[i] = e
		q.Entries[i].data = append([]byte(nil), e.data...)
	}
	return &q
}

func TestHostInstallUpgrade(t *testing.T) {
	old, dest := imageFixture(t)
	if err := old.Install(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	next := cloneHostInstallPlan(old)
	next.Entries[2].data = []byte("upgraded")
	if err := next.Upgrade(t.Context(), old, dest); err != nil {
		t.Fatal(err)
	}
	if err := next.Verify(t.Context(), dest); err != nil {
		t.Fatal("new image not published", err)
	}
	if err := old.Verify(t.Context(), dest); err == nil {
		t.Fatal("old image still matches after upgrade")
	}
	entries, err := os.ReadDir(filepath.Dir(dest))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != filepath.Base(dest) {
			t.Fatalf("rollback or staging residue remains: %s", entry.Name())
		}
	}
}

func TestHostInstallUpgradeRefusesDrift(t *testing.T) {
	old, dest := imageFixture(t)
	if err := old.Install(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "state"), []byte("changed"), 0640); err != nil {
		t.Fatal(err)
	}
	next := cloneHostInstallPlan(old)
	next.Entries[2].data = []byte("upgraded")
	if err := next.Upgrade(t.Context(), old, dest); err == nil {
		t.Fatal("drifted image upgraded")
	}
	data, err := os.ReadFile(filepath.Join(dest, "state"))
	if err != nil || string(data) != "changed" {
		t.Fatalf("old image changed after refusal: %q %v", data, err)
	}
}

func TestHostInstallUpgradeCancellationLeavesOldImage(t *testing.T) {
	old, dest := imageFixture(t)
	if err := old.Install(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	next := cloneHostInstallPlan(old)
	next.Entries[2].data = []byte("upgraded")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := next.Upgrade(ctx, old, dest); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled upgrade returned %v", err)
	}
	if err := old.Verify(t.Context(), dest); err != nil {
		t.Fatal("canceled upgrade changed old image", err)
	}
}

func TestHostInstallRollback(t *testing.T) {
	p, dest := imageFixture(t)
	// Files are populated before any ACL is applied. A duplicate user
	// makes the ACL fail after a partial write to the staging tree.
	p.Entries[0].SharedWith = 1101
	if err := p.Install(t.Context(), dest); err == nil {
		t.Fatal("invalid ACL accepted")
	}
	list, err := os.ReadDir(filepath.Dir(dest))
	if err != nil || len(list) != 0 {
		t.Fatal("staging files left behind", list, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err = p.Install(ctx, dest); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	p.Entries[0].SharedWith = 2101
	if err = p.Install(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
}

func TestHostInstallBoundary(t *testing.T) {
	p, dest := imageFixture(t)
	parent := filepath.Dir(dest)
	if err := os.Symlink(parent, filepath.Join(parent, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(parent, "public"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(parent, "public"), 0777); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"/", "image", parent + "/link/image", parent + "/public/image", parent + "/link", parent + "/./image", parent + "/../image"} {
		if err := p.Install(t.Context(), k); err == nil {
			t.Fatalf("accepted %s", k)
		}
	}
	p.Entries[0].Path = "../outside"
	if err := p.Install(t.Context(), dest); err == nil {
		t.Fatal("escaped")
	}
}

func TestHostInstallDrift(t *testing.T) {
	for _, test := range []string{"owner", "permission", "extra", "missing", "bytes", "hardlink", "symlink", "fifo", "acl", "private-acl"} {
		t.Run(test, func(t *testing.T) {
			p, dest := imageFixture(t)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(p.Install(t.Context(), dest))
			s := filepath.Join(dest, "state")
			shared := filepath.Join(dest, "data")
			switch test {
			case "owner":
				must(os.Chown(s, 1101, 6100))
			case "permission":
				must(os.Chmod(s, 0644))
			case "extra":
				must(os.WriteFile(filepath.Join(shared, "extra"), nil, 0600))
			case "missing":
				must(os.Remove(s))
			case "bytes":
				must(os.WriteFile(s, []byte("changed"), 0640))
			case "hardlink":
				must(os.Link(s, filepath.Join(filepath.Dir(dest), "copy")))
			case "symlink":
				must(os.Remove(s))
				must(os.Symlink("data/item", s))
			case "fifo":
				must(os.Remove(s))
				must(syscall.Mkfifo(s, 0640))
			case "acl":
				must(syscall.Removexattr(shared, aclDefault))
			case "private-acl":
				raw, err := sharedACL(1101, 2101, true)
				must(err)
				must(syscall.Setxattr(dest, aclDefault, raw, 0))
			}
			if err := p.Verify(t.Context(), dest); err == nil {
				t.Fatal("drift accepted")
			}
		})
	}
}
