package vmagent

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"testing/fstest"

	"wscompute/proto"
	"wscompute/station"
)

// Keep only the path, never the old DiskProjects, FileArea or service, across opens.
func recountRoot(t *testing.T) func(int64) *FolderService {
	t.Helper()
	base := t.TempDir()
	var closeCurrent func()
	t.Cleanup(func() {
		if closeCurrent != nil {
			closeCurrent()
		}
	})
	return func(quota int64) *FolderService {
		t.Helper()
		if closeCurrent != nil {
			closeCurrent()
			closeCurrent = nil
		}
		d, err := OpenDiskProjects(base)
		if err != nil {
			t.Fatal(err)
		}
		a, err := OpenFileArea(d, quota)
		if err != nil {
			d.Close()
			t.Fatal(err)
		}
		f, err := OpenFolderService(a)
		if err != nil {
			a.Close()
			d.Close()
			t.Fatal(err)
		}
		closeCurrent = func() {
			if err := errors.Join(f.Close(), a.Close(), d.Close()); err != nil {
				t.Error(err)
			}
		}
		return f
	}
}

func recountPut(t *testing.T, f *FolderService, path, data string, force bool, wantErr error) proto.PutReply {
	t.Helper()
	b := []byte(data)
	reply, err := f.put(t.Context(), proto.PutReq{Path: path, Size: int64(len(b)), Data: b, Sha256: folderSHA(b), Force: force})
	if err != wantErr {
		t.Fatalf("put %s got %v, want %v", path, err, wantErr)
	}
	return reply
}

func checkRecount(t *testing.T, f *FolderService, want int64) {
	t.Helper()
	du, err := f.usage(t.Context(), "")
	if err != nil || du.Truncated || du.Bytes != want || f.AddedBytes() != want {
		t.Errorf("du=%+v err=%v used=%d want=%d", du, err, f.AddedBytes(), want)
	}
}

func TestFileAreaRecountRestart(t *testing.T) {
	open := recountRoot(t)
	f := open(5)
	const name = "素材/书/甲"
	recountPut(t, f, name, "abc", false, nil)
	checkRecount(t, f, 3)
	f = open(5)
	checkRecount(t, f, 3)
	recountPut(t, f, "成果/乙", "xyz", false, errFolderQuota)
	if _, err := f.desktop.Lstat("成果/乙"); !os.IsNotExist(err) {
		t.Fatal("quota refusal created a file", err)
	}
	recountPut(t, f, name, "abcdef", true, errFolderQuota)
	if got, err := f.desktop.ReadFile(name); err != nil || string(got) != "abc" {
		t.Fatal(string(got), err)
	}
	if !recountPut(t, f, name, "abc", false, nil).Same {
		t.Fatal("same file not recognized")
	}
	checkRecount(t, f, 3)
	recountPut(t, f, name, "abcde", true, nil)
	checkRecount(t, f, 5)
	f = open(5)
	checkRecount(t, f, 5)
	recountPut(t, f, name, "xy", true, nil)
	checkRecount(t, f, 2)
	recountPut(t, f, "成果/乙", "xyz", false, nil)
	checkRecount(t, f, 5)
	if _, err := f.move(station.MoveReq{From: "成果/乙", To: "素材/书/乙"}); err != nil {
		t.Fatal(err)
	}
	checkRecount(t, f, 5)
	f = open(5)
	if _, err := f.remove(t.Context(), "素材/书", true); err != nil {
		t.Fatal(err)
	}
	checkRecount(t, f, 0)
	checkRecount(t, open(5), 0)
}

func TestFileAreaRecountLowerQuota(t *testing.T) {
	open := recountRoot(t)
	f := open(-1)
	const name = "顶层"
	recountPut(t, f, name, "123456", false, nil)
	f = open(3)
	checkRecount(t, f, 6)
	recountPut(t, f, "素材/新", "x", false, errFolderQuota)
	recountPut(t, f, name, "1234", true, nil)
	checkRecount(t, f, 4)
	recountPut(t, f, name, "xyz", true, nil)
	checkRecount(t, f, 3)
	f = open(0)
	checkRecount(t, f, 3)
	if _, err := f.remove(t.Context(), name, false); err != nil {
		t.Fatal(err)
	}
	checkRecount(t, f, 0)
	recountPut(t, f, name, "x", false, errFolderQuota)
	f = open(-1)
	recountPut(t, f, name, "abcde", false, nil)
	checkRecount(t, open(-1), 5)
}

func TestFileAreaRecountPublishedOnly(t *testing.T) {
	open := recountRoot(t)
	f := open(-1)
	recountPut(t, f, ".笔记/.hidden", "abc", false, nil)
	recountPut(t, f, "项目/合法.part", "xy", false, nil)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// The private guest project tree is a sibling of the desktop tree.
	skip := []byte("ignored bytes")
	must(f.store.root.WriteFile("项目/客机", skip, 0600))
	must(f.parts.WriteFile("ordinary.part", skip, 0600))
	must(f.parts.WriteFile("ordinary.json", skip, 0600))
	must(f.desktop.WriteFile("成果/.result-stale.tmp", skip, 0600))
	must(f.desktop.Mkdir("成果/.result-dir.tmp", 0700))
	must(f.desktop.WriteFile("成果/.result-dir.tmp/文件", skip, 0600))
	must(f.desktop.WriteFile("素材/中断.传输中", skip, 0600))
	must(f.desktop.Mkdir("项目/目录.传输中", 0700))
	must(f.desktop.WriteFile("项目/目录.传输中/文件", skip, 0600))
	f = open(5)
	checkRecount(t, f, 5)
	recountPut(t, f, "新", "1", false, errFolderQuota)
	for _, path := range []string{"项目/目录.传输中/文件", "成果/.result-stale.tmp", "成果/.result-dir.tmp/文件", "素材/中断.传输中"} {
		if got, err := f.desktop.ReadFile(path); err != nil || string(got) != string(skip) {
			t.Fatal(path, err)
		}
	}
	checkRecount(t, open(5), 5)
}

func TestFileAreaRecountArchiveName(t *testing.T) {
	// The local archive writer stages under .result-*.tmp. A name matching
	// another implementation's temporary convention remains user data here.
	const name = ".unpacking-abcdefghijklmnopqrstuvwxyz.tmp"
	const path = "成果/" + name + "/已发布"
	open := recountRoot(t)
	f := open(3)
	recountPut(t, f, path, "abc", false, nil)
	checkRecount(t, f, 3)
	f = open(3)
	checkRecount(t, f, 3)
	ls, err := f.list("成果")
	if err != nil || !ls.Dir || len(ls.Entries) != 1 || ls.Entries[0].Name != name || !ls.Entries[0].Dir {
		t.Fatalf("archive-like directory not listed: %+v %v", ls, err)
	}
	if got, err := f.desktop.ReadFile(path); err != nil || string(got) != "abc" {
		t.Fatal(string(got), err)
	}
	recountPut(t, f, "成果/新", "x", false, errFolderQuota)
}

func TestFileAreaRecountHardLinks(t *testing.T) {
	open := recountRoot(t)
	f := open(-1)
	recountPut(t, f, "素材/原", "abc", false, nil)
	if err := f.desktop.Link("素材/原", "成果/副本"); err != nil {
		t.Fatal(err)
	}
	f = open(7)
	checkRecount(t, f, 6)
	recountPut(t, f, "成果/副本", "1234", true, nil)
	checkRecount(t, f, 7)
	if got, err := f.desktop.ReadFile("素材/原"); err != nil || string(got) != "abc" {
		t.Fatal(string(got), err)
	}
	f = open(7)
	checkRecount(t, f, 7)
	if _, err := f.remove(t.Context(), "素材/原", false); err != nil {
		t.Fatal(err)
	}
	checkRecount(t, f, 4)
	checkRecount(t, open(7), 4)
}

func TestFileAreaRecountSymlinks(t *testing.T) {
	open := recountRoot(t)
	f := open(3)
	recountPut(t, f, "素材/文件", "abc", false, nil)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "样本"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.desktop.Name(), "外部")); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) { // ERROR_PRIVILEGE_NOT_HELD
			t.Skipf("temporary symlinks unavailable: %v", err)
		}
		t.Fatal(err)
	}
	for link, target := range map[string]string{"文件链接": "素材/文件", "目录链接": "素材", "空链接": "不存在", "循环": "."} {
		if err := f.desktop.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	checkRecount(t, open(3), 3)
}

type recountReadFailure struct{ fstest.MapFS }

func (f recountReadFailure) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == "zz" {
		return nil, fs.ErrPermission
	}
	return f.MapFS.ReadDir(name)
}

// Exercise link and special-file semantics also on hosts with no permission
// to create physical symlinks. An incomplete scan may never seed the budget.
func TestFileAreaRecountTree(t *testing.T) {
	tree := fstest.MapFS{
		"a/visible":   {Data: []byte("abc")},
		"b":           {Mode: fs.ModeSymlink, Data: []byte("a")},
		"c":           {Mode: fs.ModeSymlink, Data: []byte("a/visible")},
		"d":           {Mode: fs.ModeSymlink, Data: []byte("missing")},
		"e":           {Mode: fs.ModeSymlink, Data: []byte(".")},
		"f":           {Mode: fs.ModeNamedPipe, Data: []byte("ignored")},
		"g":           {Mode: fs.ModeSocket, Data: []byte("ignored")},
		"zz/.visible": {Data: []byte("de")},
	}
	if got, err := publishedBytes(tree); err != nil || got != 5 {
		t.Fatalf("used=%d err=%v", got, err)
	}
	if got, err := publishedBytes(recountReadFailure{tree}); !errors.Is(err, fs.ErrPermission) || got != 0 {
		t.Fatalf("partial count returned %d bytes, err=%v", got, err)
	}
}
