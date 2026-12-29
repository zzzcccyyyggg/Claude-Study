package wxbridge

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestArchiveValidationAndRevoke(t *testing.T) {
	a := testArchives(t, nil)
	for _, v := range []string{"", "..", ".", "x/y", "one\\two", "\x00", " name", "line\n", strings.Repeat("a", 256)} {
		if err := a.WriteText(v, "held", "item", "test"); err != ErrStoreUnsafe {
			t.Fatal(v, err)
		}
		if err := a.WriteText("alpha", "held", v, "text"); err != ErrStoreUnsafe {
			t.Fatal(v, err)
		}
		if err := a.Remove("alpha", v, "abc"); err != ErrStoreUnsafe {
			t.Fatal(v, err)
		}
	}
	if err := a.WriteText("alpha", "held", "empty", string([]byte{255})); err != ErrStoreUnsafe {
		t.Fatal(err)
	}
	if len(a.Entries()) != 0 {
		t.Fatal("invalid inputs persisted")
	}
	for _, peer := range []string{"alpha", "Alpha", "beta"} {
		for _, folder := range []string{"held", "outbox", "unsent"} {
			if err := a.WriteText(peer, folder, "note", peer+folder); err != nil {
				t.Fatal(err)
			}
		}
	}
	for range 2 {
		if err := a.Remove("Alpha", "unsent", "note"); err != nil {
			t.Fatal(err)
		}
		if err := a.Revoke("alpha"); err != nil {
			t.Fatal(err)
		}
	}
	if len(a.Entries()) != 5 {
		t.Fatal(a.Entries())
	}
	if _, err := a.Read("alpha", "outbox", "note"); err != os.ErrNotExist {
		t.Fatal("revoked", err)
	}
	if got, err := a.Read("Alpha", "outbox", "note"); err != nil || string(got) != "Alphaoutbox" {
		t.Fatal("cross-scope", err)
	}
	if err := a.WriteBytes("alpha", "held", "note", nil); err != nil {
		t.Fatal(err)
	}
	if got, err := a.Read("alpha", "held", "note"); err != nil || len(got) != 0 {
		t.Fatal("reused old record", err)
	}
}

func TestArchiveTamper(t *testing.T) {
	a := testArchives(t, nil)
	if err := a.WriteText("alpha", "held", "demo.txt", "hello"); err != nil {
		t.Fatal(err)
	}
	d := a.folders[archiveFolder{"alpha", "held"}]
	rec := d.files["demo.txt"]
	path := filepath.Join(d.root.Name(), rec.leaf)
	reject := func() {
		t.Helper()
		if raw, err := a.Read("alpha", "held", "demo.txt"); err != ErrStoreUnsafe || raw != nil {
			t.Fatal("unverified bytes", err)
		}
	}
	if err := os.WriteFile(path, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := d.root.Link(rec.leaf, "alias"); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := a.Remove("alpha", "held", "demo.txt"); err != ErrStoreUnsafe {
		t.Fatal("unlinked shared file", err)
	}
	if err := d.root.Remove("alias"); err != nil {
		t.Fatal(err)
	}
	if err := d.root.Rename(rec.leaf, "original"); err != nil {
		t.Fatal(err)
	}
	if err := d.root.Symlink("original", rec.leaf); err == nil {
		reject()
		if err := a.Remove("alpha", "held", "demo.txt"); err != ErrStoreUnsafe {
			t.Fatal("removed link", err)
		}
		if err := d.root.Remove(rec.leaf); err != nil {
			t.Fatal(err)
		}
	} else {
		t.Log("symlink unavailable on this host")
	}
	if err := d.root.WriteFile(rec.leaf, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := a.Remove("alpha", "held", "demo.txt"); err != ErrStoreUnsafe {
		t.Fatal("removed unrelated replacement", err)
	}
	if err := d.root.Remove(rec.leaf); err != nil {
		t.Fatal(err)
	}
	if err := d.root.Rename("original", rec.leaf); err != nil {
		t.Fatal(err)
	}
	if body, err := a.Read("alpha", "held", "demo.txt"); err != nil || string(body) != "hello" {
		t.Fatal(err)
	}
}

func TestArchiveRevokeEvenOnCleanupError(t *testing.T) {
	a := testArchives(t, nil)
	if err := a.WriteText("alpha", "outbox", "item", "original"); err != nil {
		t.Fatal(err)
	}
	dir := a.folders[archiveFolder{"alpha", "outbox"}]
	leaf := dir.files["item"].leaf
	base := dir.root.Name()
	if err := dir.root.Rename(leaf, "saved"); err != nil {
		t.Fatal(err)
	}
	if err := dir.root.WriteFile(leaf, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.Revoke("alpha"); err != ErrStoreUnsafe {
		t.Fatal("expected revoked with cleanup error", err)
	}
	if _, err := a.Read("alpha", "outbox", "item"); err != os.ErrNotExist {
		t.Fatal(err)
	}
	if err := a.WriteText("alpha", "outbox", "item", "new"); err != nil {
		t.Fatal(err)
	}
	if got, err := a.Read("alpha", "outbox", "item"); err != nil || string(got) != "new" {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(base, leaf)); err != nil || string(got) != "unrelated" {
		t.Fatal("unrelated removed", err)
	}
	for _, p := range []string{filepath.Join(base, leaf), filepath.Join(base, "saved"), base} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
}

func TestArchiveRealPruning(t *testing.T) {
	now := time.Unix(1700000000, 0)
	a := testArchives(t, func() time.Time { return now })
	clock := time.Unix(1000, 0)
	for _, folder := range []string{"outbox", "unsent", "held"} {
		if err := a.WriteText("alpha", folder, "old", "first"); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(archiveLifetime)
	if err := a.WriteText("beta", "unsent", "old", "still needed"); err != nil {
		t.Fatal(err)
	}
	for i := 200; i >= 0; i-- {
		if err := a.WriteText("beta", "held", fmt.Sprintf("%03d", i), "x"); err != nil {
			t.Fatal(err)
		}
	}
	low := int64(12)
	var h Housekeeper
	tick := func() (HousekeepingResult, []ArchiveItem) {
		t.Helper()
		plan, removed, err := a.Housekeep(&h, clock, false, &low, []string{"甲"})
		if err != nil {
			t.Fatal(err)
		}
		return plan, removed
	}
	if plan, removed := tick(); !plan.Ran || len(plan.Notices) != 1 || len(plan.Drop) != 1 || len(removed) != 1 || removed[0].Store != "beta" || removed[0].Name != "000" {
		t.Fatal(plan, removed)
	}
	now = now.Add(time.Second)
	if plan, _ := tick(); plan.Ran {
		t.Fatal("early scan")
	}
	clock = clock.Add(time.Hour)
	if plan, removed := tick(); !plan.Ran || len(plan.Notices) != 0 || len(removed) != 3 || len(a.Entries()) != 201 {
		t.Fatal(plan, removed)
	}
	if _, err := a.Read("alpha", "held", "old"); err != os.ErrNotExist {
		t.Fatal(err)
	}
	if got, err := a.Read("beta", "unsent", "old"); err != nil || string(got) != "still needed" {
		t.Fatal(err)
	}
}

func TestArchiveConcurrentCreate(t *testing.T) {
	a := testArchives(t, nil)
	var wg sync.WaitGroup
	results := make(chan error, 12)
	for range cap(results) {
		wg.Go(func() { results <- a.WriteText("alpha", "outbox", "same", "message") })
	}
	wg.Wait()
	close(results)
	stored := 0
	for err := range results {
		if err == nil {
			stored++
		} else if err != os.ErrExist {
			t.Fatal(err)
		}
	}
	if stored != 1 || len(a.Entries()) != 1 {
		t.Fatal(stored)
	}
}
