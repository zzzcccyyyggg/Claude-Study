package vmagent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openTestDisk(t *testing.T, root string) *DiskProjects {
	t.Helper()
	d, err := OpenDiskProjects(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}
func diskStep(t *testing.T, d *DiskProjects, q request, wantErr bool) result {
	t.Helper()
	q.Project = "小项目"
	q.ID = strings.Repeat("1", 32)
	r, err := d.Apply(q)
	if (err != nil) != wantErr {
		t.Fatalf("%s err=%v wantErr=%v", q.Op, err, wantErr)
	}
	return r
}
func TestDiskRestartAndLocalChange(t *testing.T) {
	base := t.TempDir()
	d := openTestDisk(t, base)
	run := func(q request) result { t.Helper(); return diskStep(t, d, q, false) }
	reject := func(q request) { t.Helper(); diskStep(t, d, q, true) }
	f := file("text", "abc")
	begin := func() { run(request{Op: "begin"}); run(request{Op: "manifest", Entries: []entry{f}}) }
	begin()
	reject(request{Op: "plan", Offset: 1})
	if p := run(request{Op: "plan"}); len(p.Items) != 1 || p.Items[0].Value != f.Hash {
		t.Fatal(p)
	}
	if w := run(request{Op: "want", Hash: f.Hash}); w.Size != 3 {
		t.Fatal(w)
	}
	reject(request{Op: "commit"})
	reject(request{Op: "blob", Hash: f.Hash, Data: []byte("bad"), Final: true})
	run(request{Op: "blob", Hash: f.Hash, Data: []byte("a")})
	reject(request{Op: "blob", Hash: f.Hash, Offset: 2, Data: []byte("b")})
	run(request{Op: "blob", Hash: f.Hash, Offset: 1, Data: []byte("bc"), Final: true})
	run(request{Op: "commit"})
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d = openTestDisk(t, base)
	begin()
	if p := run(request{Op: "plan"}); len(p.Items) != 0 {
		t.Fatal(p)
	}
	run(request{Op: "commit"})
	fname := filepath.Join(base, projectDir, "小项目", f.Path)
	run(request{Op: "begin"})
	if p := run(request{Op: "plan"}); len(p.Items) != 1 || p.Items[0].Kind != "delete" {
		t.Fatal(p)
	}
	if err := os.WriteFile(fname, []byte("本地"), 0600); err != nil {
		t.Fatal(err)
	}
	reject(request{Op: "commit"})
	run(request{Op: "abort"})
	verify := func(path string) {
		t.Helper()
		if b, err := os.ReadFile(path); err != nil || string(b) != "本地" {
			t.Fatal(err, string(b))
		}
	}
	verify(fname)
	run(request{Op: "begin"})
	if p := run(request{Op: "plan"}); len(p.Items) != 2 || p.Items[1].Kind != "backup" {
		t.Fatal(p)
	}
	r := run(request{Op: "commit"})
	if !strings.HasPrefix(r.BackupDir, "/home/dev/.pc/sync/") {
		t.Fatal(r)
	}
	verify(filepath.Join(base, filepath.FromSlash(strings.TrimPrefix(r.BackupDir, "/home/dev/")), f.Path))
	if _, err := os.Stat(fname); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestDiskSessionExpiryAndMarker(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "untouched"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	if d, err := OpenDiskProjects(base); err == nil {
		d.Close()
		t.Fatal("accepted unrelated folder")
	}
	d := openTestDisk(t, t.TempDir())
	clock := time.Unix(1, 0)
	d.now = func() time.Time { return clock }
	diskStep(t, d, request{Op: "begin"}, false)
	active := d.tx
	diskStep(t, d, request{Op: "begin"}, false)
	if d.tx != active {
		t.Fatal("duplicate begin replaced the active transaction")
	}
	conflict := request{Op: "begin", Project: active.project, ID: strings.Repeat("2", 32)}
	if _, err := d.Apply(conflict); err == nil || d.tx != active {
		t.Fatal("new transaction took over an active project")
	}
	stage := d.tx.stage
	clock = clock.Add(sessionTTL + time.Second)
	diskStep(t, d, request{Op: "plan"}, true)
	if _, err := d.root.Lstat(stage); !os.IsNotExist(err) {
		t.Fatalf("expired work remains: %v", err)
	}
	diskStep(t, d, request{Op: "begin"}, false)
	a, b := "-----BEGIN TEST PRIV", "ATE KEY-----"
	f := file("text", a+b)
	diskStep(t, d, request{Op: "manifest", Entries: []entry{f}}, false)
	diskStep(t, d, request{Op: "plan"}, false)
	diskStep(t, d, request{Op: "blob", Data: []byte(a), Hash: f.Hash}, false)
	diskStep(t, d, request{Op: "blob", Data: []byte(b), Offset: int64(len(a)), Hash: f.Hash, Final: true}, true)
	diskStep(t, d, request{Op: "commit"}, true)
	diskStep(t, d, request{Op: "abort"}, false)
}

func TestLinkPlan(t *testing.T) {
	link := func(p, dest string) entry { return entry{Path: p, Kind: "link", Target: dest} }
	for _, trial := range []struct {
		entries []entry
		reject  bool
	}{
		{[]entry{link("a", "b"), link("b", "a")}, true},
		{[]entry{link("a", "."), link("b", "a/../outside")}, true},
		{[]entry{{Path: "dir", Kind: "dir"}, link("dir/a", "../file"), file("file", "ok")}, false},
	} {
		var m MemoryProjects
		step(t, &m, request{Op: "begin"}, false)
		step(t, &m, request{Op: "manifest", Entries: trial.entries}, false)
		step(t, &m, request{Op: "plan"}, trial.reject)
	}
}
