package vmagent

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

func openReuseDisk(t *testing.T, base string) *FolderService {
	t.Helper()
	d, err := OpenDiskProjects(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	a, err := OpenFileArea(d, -1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	f, err := OpenFolderService(a)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestFolderReuseIndexRecovery(t *testing.T) {
	data := bytes.Repeat([]byte("V"), station.InlineBytes+9)
	const src = "素材/报告.txt"
	for _, mode := range []string{"missing", "truncated", "other_version", "too_large", "unwritable", "read_only", "other_desktop"} {
		t.Run(mode, func(t *testing.T) {
			base := t.TempDir()
			t.Run("publish", func(t *testing.T) {
				f := openReuseDisk(t, base)
				uploadReuseSource(t, f, src, data, true)
				if len(f.known) != 1 || f.AddedBytes() != int64(len(data)) {
					t.Fatal(f.known, f.AddedBytes())
				}
			})
			record := filepath.Join(base, filepath.FromSlash(folderHashFile))
			if _, e := os.Stat(record); e != nil {
				t.Fatal(e)
			}
			var err error
			switch mode {
			case "missing":
				err = os.Remove(record)
			case "truncated":
				err = os.Truncate(record, 13)
			case "other_version":
				b, e := os.ReadFile(record)
				if e != nil {
					t.Fatal(e)
				}
				err = os.WriteFile(record, bytes.Replace(b, []byte(`"v":1`), []byte(`"v":9`), 1), 0600)
			case "too_large":
				err = os.Truncate(record, folderHashBytes+1)
			case "unwritable":
				if e := os.Remove(record); e != nil {
					t.Fatal(e)
				}
				err = os.Mkdir(record, 0700)
			case "read_only":
				err = os.Chmod(record, 0400)
				t.Cleanup(func() { os.Chmod(record, 0600) })
			case "other_desktop":
				base = t.TempDir()
			}
			if err != nil {
				t.Fatal(err)
			}
			f := openReuseDisk(t, base)
			q := reuseRequest("成果/副本.txt", data)
			if mode == "read_only" {
				old, e := os.Stat(record)
				if e != nil {
					t.Fatal(e)
				}
				f.loadHashes()
				if _, e = f.list("素材"); e != nil {
					t.Fatal(e)
				}
				if now, e := os.Stat(record); e != nil || !unchanged(old, now) {
					t.Fatal("read-only reopen changed the index", e)
				}
				expectReused(t, f, q, src)
			} else {
				uploadReuseSource(t, f, q.Path, data, true)
				expectReused(t, f, reuseRequest("成果/下一个.txt", data), q.Path)
			}
			if mode != "other_desktop" {
				if got, e := f.desktop.ReadFile(src); e != nil || !bytes.Equal(got, data) {
					t.Fatal(e)
				}
			}
			usage, e := f.usage(t.Context(), "")
			if e != nil || usage.Bytes != f.AddedBytes() || usage.Files*int64(len(data)) != usage.Bytes {
				t.Fatal(usage, e)
			}
		})
	}
}

func TestFolderReuseIndexBound(t *testing.T) {
	f := newTestFolder(t, -1)
	f.loadHashes()
	data := bytes.Repeat([]byte("L"), station.InlineBytes+19)
	sha := folderSHA(data)
	// Simulate a full cache with old, unavailable candidates. No large
	// fixture files are necessary to check index maintenance.
	for i := range folderHashLimit {
		name := fmt.Sprintf("素材/old-%04d", i)
		f.known[name] = folderHash{Path: name, Size: int64(len(data)), Modified: 1, SHA: sha, Seen: int64(i)}
	}
	const target = "成果/New.bin"
	if err := f.desktop.WriteFile(target, data, 0600); err != nil {
		t.Fatal(err)
	}
	f.rememberHash(target, int64(len(data)), sha, true)
	f.known = nil
	f.loadHashes()
	if len(f.known) != 5000 || f.known[strings.ToLower(target)].Path != target ||
		f.known["素材/old-0000"].Path != "" || f.known["素材/old-0001"].Path == "" {
		t.Fatal("wrong retention order", len(f.known))
	}
}

func TestFolderReuseReadOnlyDownload(t *testing.T) {
	const name = "成果/原件.bin"
	const other = "素材/已放.bin"
	data := bytes.Repeat([]byte("P"), station.InlineBytes+11)
	f := newTestFolder(t, -1)
	if err := f.desktop.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	grant, e := f.get(t.Context(), proto.GetReq{Path: name, Xfer: "download"})
	if e != nil || grant.(proto.GetReply).Xfer != "download" {
		t.Fatal(grant, e)
	}
	r, e := f.slice(t.Context(), station.FileSlice{Op: "sum", Xfer: "download"})
	if e != nil || r.(proto.SumReply).Sha256 != folderSHA(data) {
		t.Fatal(r, e)
	}
	if _, e := f.store.root.Lstat(folderHashFile); !os.IsNotExist(e) {
		t.Fatal("download wrote an index", e)
	}
	expectReused(t, f, reuseRequest(other, data), name)
	f.known = nil
	f.loadHashes()
	if len(f.known) != 1 || f.known[other].Path != other {
		t.Fatal("download persisted as an upload", f.known)
	}
}

func TestFolderReuseConcurrentClose(t *testing.T) {
	base := t.TempDir()
	data := bytes.Repeat([]byte("J"), station.InlineBytes+5)
	const src = "素材/1.bin"
	const first = "成果/2.bin"
	const second = "成果/3.bin"
	t.Run("concurrent", func(t *testing.T) {
		f := openReuseDisk(t, base)
		uploadReuseSource(t, f, src, data, true)
		g, e := OpenFolderService(f.FileArea)
		if e != nil {
			t.Fatal(e)
		}
		defer g.Close()
		entered, resume := make(chan struct{}), make(chan struct{})
		var once sync.Once
		f.AllowReuse = func(a, b string) bool {
			once.Do(func() { close(entered); <-resume })
			return true
		}
		start := func(service *FolderService, dst string) <-chan error {
			m, e := proto.NewMsg("put", 1, reuseRequest(dst, data))
			if e != nil {
				t.Fatal(e)
			}
			result := make(chan error, 1)
			go func() {
				r, e := service.Handle(t.Context(), m)
				var out proto.PutReply
				if e == nil && (r.T != "reply" || r.ID != m.ID || r.Decode(&out) != nil || !out.Done || out.From == "") {
					e = fmt.Errorf("unexpected %s reply: %+v", dst, out)
				}
				result <- e
			}()
			return result
		}
		a := start(f, first)
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			close(resume)
			t.Fatal("registration never started")
		}
		b := start(g, second)
		finished := make(chan error, 1)
		go func() { finished <- f.Close() }()
		close(resume)
		for _, ch := range []<-chan error{a, b, finished} {
			if e := <-ch; e != nil {
				t.Fatal(e)
			}
		}
		m, _ := proto.NewMsg("put", 2, reuseRequest("成果/关闭后.bin", data))
		r, e := f.Handle(t.Context(), m)
		if e != nil || r.T != "error" || f.AddedBytes() != 3*int64(len(data)) {
			t.Fatal(r, e, f.AddedBytes())
		}
	})
	f := openReuseDisk(t, base)
	f.loadHashes()
	if len(f.known) != 3 || f.AddedBytes() != 3*int64(len(data)) {
		t.Fatal(f.known, f.AddedBytes())
	}
}
