package vmagent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/vmproto"
)

// All project and transaction paths in these tests belong to one TempDir.
type diskFixture struct {
	t          *testing.T
	base, tree string
	d          *DiskProjects
	seq        int
}

func newDiskFixture(t *testing.T) *diskFixture {
	base := t.TempDir()
	return &diskFixture{t: t, base: base, tree: filepath.Join(base, projectDir, "demo"), d: openTestDisk(t, base)}
}

func (f *diskFixture) local(rel string) string {
	return filepath.Join(f.tree, filepath.FromSlash(rel))
}

func (f *diskFixture) put(rel, text string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.local(rel)), 0700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.local(rel), []byte(text), 0600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *diskFixture) stat(rel string) os.FileInfo {
	f.t.Helper()
	in, err := os.Open(f.local(rel))
	if err != nil {
		f.t.Fatal(err)
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		f.t.Fatal(err)
	}
	return st
}

func (f *diskFixture) verify(rel, text string, before os.FileInfo) {
	f.t.Helper()
	got, err := os.ReadFile(f.local(rel))
	if err != nil || string(got) != text {
		f.t.Fatalf("contents of %s: %q, %v", rel, got, err)
	}
	if before != nil && !os.SameFile(before, f.stat(rel)) {
		f.t.Fatalf("replaced %s", rel)
	}
}

func (f *diskFixture) send(q request) (result, error) {
	q.Project, q.ID = "demo", fmt.Sprintf("%032x", f.seq)
	return f.d.Apply(q)
}

func (f *diskFixture) step(q request) result {
	f.t.Helper()
	r, err := f.send(q)
	if err != nil {
		f.t.Fatalf("%s: %v", q.Op, err)
	}
	return r
}

func (f *diskFixture) plan(entries []entry, blobs ...string) result {
	f.t.Helper()
	f.seq++
	f.step(request{Op: "begin"})
	if len(entries) > 0 {
		f.step(request{Op: "manifest", Entries: entries})
	}
	r := f.step(request{Op: "plan"})
	if !r.Done || r.Next != int64(len(r.Items)) {
		f.t.Fatal("expected one plan page", r)
	}
	for _, text := range blobs {
		f.step(request{Op: "blob", Hash: file("x", text).Hash, Data: []byte(text), Final: true})
	}
	return r
}

func TestDiskProjectSelectiveCommit(t *testing.T) {
	for _, change := range []string{"preserve", "edit", "create", "remove", "tracked_edit", "reuse", "empty"} {
		t.Run(change, func(t *testing.T) {
			f := newDiskFixture(t)
			entries := []entry{{Kind: "dir", Path: "src"}, file("src/main", "before"), file("src/notes", "memo")}
			if change == "empty" {
				entries = nil
			}
			if change != "empty" {
				f.plan(entries, "before", "memo")
				f.step(request{Op: "commit"})
			}
			f.put("src/generated", "initial")
			artifact, folder, project := f.stat("src/generated"), f.stat("src"), f.stat(".")
			var notes os.FileInfo
			if change != "empty" {
				notes = f.stat("src/notes")
				entries[1] = file("src/main", "after")
				if change == "reuse" {
					entries = append(entries, file("src/copied", "memo"))
				}
				p := f.plan(entries, "after")
				if len(p.Items) != 1 || p.Items[0].Kind != "need" {
					t.Fatal("unexpected plan", p)
				}
			} else {
				f.plan(entries)
			}
			switch change {
			case "edit":
				f.put("src/generated", "guest edit")
			case "create":
				f.put("src/temp", "temporary")
			case "remove":
				if err := os.Remove(f.local("src/generated")); err != nil {
					t.Fatal(err)
				}
			case "tracked_edit", "reuse":
				f.put("src/notes", "edited after plan")
			}
			if r := f.step(request{Op: "commit"}); r.BackupDir != "" {
				t.Fatal("unexpected backup", r)
			}
			if !os.SameFile(project, f.stat(".")) || !os.SameFile(folder, f.stat("src")) {
				t.Fatal("unrelated project directory was replaced")
			}
			switch change {
			case "edit":
				f.verify("src/generated", "guest edit", artifact)
			case "remove":
				if _, err := os.Lstat(f.local("src/generated")); !os.IsNotExist(err) {
					t.Fatal("deleted output restored", err)
				}
			default:
				f.verify("src/generated", "initial", artifact)
			}
			if change == "create" {
				f.verify("src/temp", "temporary", nil)
			}
			if change == "empty" {
				return
			}
			f.verify("src/main", "after", nil)
			if change != "tracked_edit" && change != "reuse" {
				f.verify("src/notes", "memo", notes)
				return
			}
			f.verify("src/notes", "edited after plan", notes)
			if change == "reuse" {
				f.verify("src/copied", "memo", nil)
			}
			if err := f.d.Close(); err != nil {
				t.Fatal(err)
			}
			f.d = openTestDisk(t, f.base)
			var blobs []string
			if change == "tracked_edit" {
				blobs = []string{"memo"}
			}
			r := f.plan(entries, blobs...)
			if !slices.Contains(r.Items, vmproto.ProjectSyncItem{Kind: "backup", Value: "src/notes"}) {
				t.Fatal("next plan missed guest edit", r)
			}
			r = f.step(request{Op: "commit"})
			dir, ok := strings.CutPrefix(r.BackupDir, "/home/dev/")
			if !ok || !filepath.IsLocal(dir) {
				t.Fatal("invalid backup directory", r)
			}
			if got, err := os.ReadFile(filepath.Join(f.base, filepath.FromSlash(dir), "src", "notes")); err != nil || string(got) != "edited after plan" {
				t.Fatalf("lost edit: %q, %v", got, err)
			}
			f.verify("src/notes", "memo", nil)
		})
	}
}

func TestDiskProjectUnchangedMetadata(t *testing.T) {
	f := newDiskFixture(t)
	f.put("a", "same")
	before := f.stat("a")
	r := f.plan([]entry{file("a", "same")})
	if len(r.Items) != 0 || len(f.d.tx.writes) != 0 {
		t.Fatal(r)
	}
	stamp := time.Unix(1234567890, 0)
	if err := os.Chtimes(f.local("a"), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	f.step(request{Op: "commit"})
	f.verify("a", "same", before)
	if !f.stat("a").ModTime().Equal(stamp) {
		t.Fatal("overwrote a local metadata edit")
	}
}

func TestDiskProjectWriteConflict(t *testing.T) {
	for _, change := range []string{"edit", "remove", "new", "replace_parent"} {
		t.Run(change, func(t *testing.T) {
			f := newDiskFixture(t)
			entries := []entry{{Kind: "dir", Path: "src"}, file("src/a", "old")}
			f.plan(entries, "old")
			f.step(request{Op: "commit"})
			entries[1] = file("src/a", "new")
			if change == "new" {
				entries[1] = file("src/b", "new")
				entries = append(entries, file("src/a", "old"))
			}
			f.plan(entries, "new")
			before := f.stat("src/a")
			switch change {
			case "edit":
				f.put("src/a", "usr")
				if err := os.Chtimes(f.local("src/a"), before.ModTime(), before.ModTime()); err != nil {
					t.Fatal(err)
				}
			case "remove":
				if err := os.Remove(f.local("src/a")); err != nil {
					t.Fatal(err)
				}
			case "new":
				f.put("src/b", "created")
			case "replace_parent":
				if err := os.Rename(f.local("src"), f.local("other")); err != nil {
					t.Fatal(err)
				}
				f.put("src/a", "old")
				if err := os.Chtimes(f.local("src/a"), before.ModTime(), before.ModTime()); err != nil {
					t.Fatal(err)
				}
			}
			var changed *vmproto.Error
			if _, err := f.send(request{Op: "commit"}); !errors.As(err, &changed) || changed.Code != "sync_changed" || !f.d.SyncActive() {
				t.Fatalf("missed target conflict: %v", err)
			}
			f.step(request{Op: "abort"})
			switch change {
			case "edit":
				f.verify("src/a", "usr", before)
			case "remove":
				if _, err := os.Lstat(f.local("src/a")); !os.IsNotExist(err) {
					t.Fatal("restored deleted target", err)
				}
			case "new":
				f.verify("src/b", "created", nil)
			case "replace_parent":
				f.verify("src/a", "old", nil)
				f.verify("other/a", "old", before)
			}
		})
	}
}

func TestDiskProjectDirectoryChanges(t *testing.T) {
	for _, change := range []string{"retain_output", "prune_empty", "replace_directory", "replace_file", "new_project", "hardlink"} {
		t.Run(change, func(t *testing.T) {
			f := newDiskFixture(t)
			parent := entry{Kind: "dir", Path: "out"}
			child := file("out/source", "source")
			switch change {
			case "new_project":
				f.plan([]entry{file("first", "data")}, "data")
				f.put("generated", "unrelated")
				root, extra := f.stat("."), f.stat("generated")
				f.step(request{Op: "commit"})
				if !os.SameFile(root, f.stat(".")) {
					t.Fatal("replaced newly created project")
				}
				f.verify("generated", "unrelated", extra)
				f.verify("first", "data", nil)
				return
			case "replace_file":
				f.plan([]entry{file("out", "single")}, "single")
				f.step(request{Op: "commit"})
				f.plan([]entry{parent, child}, "source")
				f.step(request{Op: "commit"})
				f.verify("out/source", "source", nil)
				return
			}
			f.plan([]entry{parent, child}, "source")
			f.step(request{Op: "commit"})
			folder := f.stat("out")
			var existing os.FileInfo
			var desired []entry
			var data []string
			switch change {
			case "retain_output":
				f.put("out/result", "generated")
				existing = f.stat("out/result")
			case "hardlink":
				f.put("out/side", "guest")
				if err := os.Link(f.local("out/side"), f.local("out/result")); err != nil {
					t.Skipf("hard links unavailable: %v", err)
				}
				existing = f.stat("out/result")
			case "replace_directory":
				desired = []entry{file("out", "replacement")}
				data = []string{"replacement"}
			}
			f.plan(desired, data...)
			f.step(request{Op: "commit"})
			switch change {
			case "retain_output", "hardlink":
				text := "generated"
				if change == "hardlink" {
					text = "guest"
					f.verify("out/side", text, existing)
				}
				f.verify("out/result", text, existing)
				if !os.SameFile(folder, f.stat("out")) {
					t.Fatal("nonempty parent replaced")
				}
				if _, err := os.Stat(f.local("out/source")); !os.IsNotExist(err) {
					t.Fatal("tracked old child remained", err)
				}
				if r := f.plan(nil); len(r.Items) != 0 {
					t.Fatal("guest output became tracked", r)
				}
				f.step(request{Op: "commit"})
				f.verify("out/result", text, existing)
			case "prune_empty":
				if _, err := os.Stat(f.local("out")); !os.IsNotExist(err) {
					t.Fatal("empty directory remained", err)
				}
			case "replace_directory":
				f.verify("out", "replacement", nil)
			}
		})
	}
}

func TestDiskProjectRollbackPreservesFiles(t *testing.T) {
	for _, failure := range []string{"blocked_directory", "metadata", "staged_data", "backup_exists"} {
		t.Run(failure, func(t *testing.T) {
			f := newDiskFixture(t)
			f.d.now = func() time.Time { return time.Date(2026, 4, 3, 2, 1, 0, 0, time.UTC) }
			dir := entry{Kind: "dir", Path: "z"}
			initial := []entry{file("a", "before"), file("gone", "before"), dir, file("z/child", "child")}
			f.plan(initial, "before", "child")
			f.step(request{Op: "commit"})
			f.put("a", "guest edit")
			a, gone, child := f.stat("a"), f.stat("gone"), f.stat("z/child")
			updated := []entry{file("a", "new"), file("b", "new"), file("z", "new")}
			f.plan(updated, "new")
			tx := f.d.tx
			backup := filepath.Join(f.base, stateDir, "盖掉之前", "20260403T020100Z-"+tx.id)
			switch failure {
			case "blocked_directory":
				f.put("z/generated", "keep")
			case "metadata":
				if err := f.d.root.WriteFile(tx.manifestFile, []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
			case "staged_data":
				if err := f.d.root.WriteFile(filepath.Join(tx.stage, file("x", "new").Hash), []byte("bad"), 0600); err != nil {
					t.Fatal(err)
				}
			case "backup_exists":
				if err := os.MkdirAll(backup, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(backup, "preserve"), []byte("prior"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			manifest, err := f.d.root.ReadFile(tx.manifestFile)
			if err != nil {
				t.Fatal(err)
			}
			if r, err := f.send(request{Op: "commit"}); err == nil || r.BackupDir != "" || !f.d.SyncActive() {
				t.Fatalf("unconfirmed commit %+v, %v", r, err)
			}
			f.verify("a", "guest edit", a)
			f.verify("gone", "before", gone)
			f.verify("z/child", "child", child)
			if _, err := os.Lstat(f.local("b")); !os.IsNotExist(err) {
				t.Fatal("partial write", err)
			}
			got, err := f.d.root.ReadFile(tx.manifestFile)
			if err != nil || string(got) != string(manifest) {
				t.Fatal("previous manifest changed", err)
			}
			if failure == "blocked_directory" {
				f.verify("z/generated", "keep", nil)
			}
			if failure == "backup_exists" {
				if got, err := os.ReadFile(filepath.Join(backup, "preserve")); err != nil || string(got) != "prior" {
					t.Fatal("old backup overwritten", err)
				}
			} else if _, err := os.Lstat(backup); !os.IsNotExist(err) {
				t.Fatal("left an unconfirmed backup", err)
			}
			f.step(request{Op: "abort"})
			if _, err := f.d.root.Lstat(tx.stage); !os.IsNotExist(err) {
				t.Fatal("rollback not cleaned", err)
			}
			if failure == "blocked_directory" {
				if err := os.Remove(f.local("z/generated")); err != nil {
					t.Fatal(err)
				}
				f.plan(updated, "new")
				r := f.step(request{Op: "commit"})
				if r.BackupDir == "" {
					t.Fatal("retry lost guest edit")
				}
				f.verify("z", "new", nil)
			}
		})
	}
}

func TestDiskProjectInterruptedPublish(t *testing.T) {
	for _, failure := range []string{"pending", "concurrent", "retained", "unsaved"} {
		t.Run(failure, func(t *testing.T) {
			f := newDiskFixture(t)
			e := file("entry", "old")
			f.plan([]entry{e}, "old")
			f.step(request{Op: "commit"})
			e = file("entry", "new")
			f.plan([]entry{e}, "new")
			c := f.d.tx.publication(f.d.root, f.d.view)
			if err := c.prepare(f.d.now()); err != nil {
				t.Fatal(err)
			}
			if err := c.apply("entry", e); err != nil {
				t.Fatal(err)
			}
			f.verify("entry", "new", nil)
			if len(c.edits) != 1 || c.edits[0].saved == "" {
				t.Fatal("missing original")
			}
			saved := c.edits[0].saved
			switch failure {
			case "pending":
				if err := f.d.root.Remove(c.pending); err != nil {
					t.Fatal(err)
				}
			case "concurrent":
				// Replace the visible file after publication but before
				// acknowledging the new manifest.
				if err := os.Remove(f.local("entry")); err != nil {
					t.Fatal(err)
				}
				f.put("entry", "user version")
			case "retained":
				if err := f.d.root.WriteFile(saved, []byte("open handle edit"), 0600); err != nil {
					t.Fatal(err)
				}
			case "unsaved":
				f.put("entry", "other edit")
			}
			if err := c.finish(); err == nil {
				t.Fatal("accepted a failed publication")
			}
			rollback := c.rollback()
			conflict := failure == "concurrent" || failure == "unsaved"
			if (rollback != nil) != conflict {
				t.Fatalf("rollback: %v", rollback)
			}
			f.step(request{Op: "abort"})
			if err := f.d.Close(); err != nil {
				t.Fatal(err)
			}
			f.d = openTestDisk(t, f.base)
			if conflict {
				want := "user version"
				if failure == "unsaved" {
					want = "other edit"
				}
				f.verify("entry", want, nil)
				if got, err := f.d.root.ReadFile(saved); err != nil || string(got) != "old" {
					t.Fatalf("lost original: %q %v", got, err)
				}
				if r := f.plan([]entry{e}, "new"); !slices.Contains(r.Items, vmproto.ProjectSyncItem{Kind: "backup", Value: "entry"}) {
					t.Fatal("missing new edit", r)
				}
				f.step(request{Op: "abort"})
				f.verify("entry", want, nil)
			} else {
				want := "old"
				if failure == "retained" {
					want = "open handle edit"
				}
				f.verify("entry", want, nil)
				if _, err := f.d.root.Lstat(c.stage); !os.IsNotExist(err) {
					t.Fatal("completed rollback left a stage", err)
				}
			}
		})
	}
}

func TestDiskProjectCaseDistinctOutput(t *testing.T) {
	f := newDiskFixture(t)
	f.put("Result.txt", "generated")
	before := f.stat("Result.txt")
	_, lookup := os.Lstat(f.local("result.txt"))
	f.seq++
	f.step(request{Op: "begin"})
	want := file("result.txt", "new")
	f.step(request{Op: "manifest", Entries: []entry{want}})
	p, err := f.send(request{Op: "plan"})
	switch {
	case lookup == nil:
		if err == nil {
			t.Fatalf("claimed differently named file as a backup: %+v", p)
		}
		f.step(request{Op: "abort"})
	case os.IsNotExist(lookup):
		if err != nil || len(p.Items) != 1 || p.Items[0].Kind != "need" {
			t.Fatal(p, err)
		}
		f.step(request{Op: "blob", Hash: want.Hash, Data: []byte("new"), Final: true})
		f.step(request{Op: "commit"})
		f.verify("result.txt", "new", nil)
	default:
		t.Fatal(lookup)
	}
	f.verify("Result.txt", "generated", before)
}

func TestDiskProjectManifestBudget(t *testing.T) {
	f := newDiskFixture(t)
	f.seq++
	f.step(request{Op: "begin"})
	entries := make([]entry, vmproto.MaxSyncTotal/vmproto.MaxSyncFile)
	for i := range entries {
		entries[i] = file(fmt.Sprint(i), "synthetic")
		entries[i].Size = vmproto.MaxSyncFile
	}
	f.step(request{Op: "manifest", Entries: entries})
	next := int64(len(entries))
	if _, err := f.send(request{Op: "manifest", Offset: next, Entries: []entry{file("too", "large")}}); err == nil {
		t.Fatal("accepted total above bound")
	}
	large := file("huge", "test")
	large.Size = vmproto.MaxSyncFile + 1
	if _, err := f.send(request{Op: "manifest", Offset: next, Entries: []entry{large}}); err == nil {
		t.Fatal("accepted oversized file")
	}
	if _, err := f.send(request{Op: "manifest", Offset: vmproto.MaxSyncEntries, Entries: []entry{file("extra", "")}}); err == nil {
		t.Fatal("accepted excess entries")
	}
	if f.d.tx.total != vmproto.MaxSyncTotal || len(f.d.tx.entries) != len(entries) {
		t.Fatal("failed page changed accepted quota")
	}
	f.step(request{Op: "abort"})
}

func TestDiskProjectSingleSource(t *testing.T) {
	for _, when := range []string{"before_plan", "after_plan"} {
		t.Run(when, func(t *testing.T) {
			f := newDiskFixture(t)
			f.put("source", "local")
			before := f.stat("source")
			e := file("source", "replacement")
			if when == "after_plan" {
				f.plan([]entry{e}, "replacement")
			} else {
				f.seq++
				f.step(request{Op: "begin"})
				f.step(request{Op: "manifest", Entries: []entry{e}})
			}
			if err := os.Link(f.local("source"), f.local("alias")); err != nil {
				t.Skipf("hard links unavailable: %v", err)
			}
			op := "plan"
			if when == "after_plan" {
				op = "commit"
			}
			if _, err := f.send(request{Op: op}); err == nil {
				t.Fatal("accepted a source with another hard link")
			}
			f.step(request{Op: "abort"})
			f.verify("source", "local", before)
			f.verify("alias", "local", before)
			if err := os.Remove(f.local("alias")); err != nil {
				t.Fatal(err)
			}
			f.plan([]entry{e}, "replacement")
			if r := f.step(request{Op: "commit"}); r.BackupDir == "" {
				t.Fatal("expected backup")
			}
			f.verify("source", "replacement", nil)
		})
	}
}

func TestDiskProjectDonorChangeDuringPlan(t *testing.T) {
	f := newDiskFixture(t)
	f.put("one", "111")
	f.put("two", "222")
	entries := []entry{file("one", "111"), file("two", "222"), file("copy1", "111"), file("copy2", "222")}
	f.seq++
	f.step(request{Op: "begin"})
	f.step(request{Op: "manifest", Entries: entries})
	// Split observation from local reuse to change the second donor
	// deterministically, after both hashes have been inspected.
	next := *f.d.tx
	if err := next.inspect(f.d.root, f.d.view); err != nil {
		t.Fatal(err)
	}
	if err := next.plan(); err != nil {
		t.Fatal(err)
	}
	f.put("two", "333")
	var changed *vmproto.Error
	if err := next.stageLocal(f.d.root); !errors.As(err, &changed) || changed.Code != "sync_changed" || !strings.Contains(changed.Msg, "two") {
		t.Fatal(err)
	}
	for _, e := range entries[:2] {
		if _, err := f.d.root.Lstat(filepath.Join(next.stage, e.Hash)); !os.IsNotExist(err) {
			t.Fatal("left partial reuse", err)
		}
	}
	f.verify("two", "333", nil)
	p := f.step(request{Op: "plan"})
	if !slices.Contains(p.Items, vmproto.ProjectSyncItem{Kind: "need", Value: entries[1].Hash}) {
		t.Fatal("missing upload after donor changed", p)
	}
	f.step(request{Op: "abort"})
}
