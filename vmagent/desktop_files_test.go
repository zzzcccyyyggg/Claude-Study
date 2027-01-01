package vmagent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"wscompute/station"
)

func testArea(t *testing.T, quota int64) (*FileArea, string) {
	t.Helper()
	home := t.TempDir()
	d, err := OpenDiskProjects(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	f, err := OpenFileArea(d, quota)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f, home
}
func TestIsolatedFileCopies(t *testing.T) {
	f, home := testArea(t, 6)
	c := context.Background()
	q := station.VMFileRequest{Path: "素材/示例.txt", Guest: "/home/dev/工作/文件.txt"}
	for _, v := range []string{"", "123456"} {
		if err := f.desktop.WriteFile(q.Path, []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
		res, err := f.Copy(c, true, q)
		if err != nil || res.Path != q.Guest || res.Bytes != int64(len(v)) {
			t.Fatal(res, err)
		}
		out, err := f.Copy(c, false, station.VMFileRequest{Guest: q.Guest})
		if err != nil || out.Renamed != (v != "") {
			t.Fatal(out, err)
		}
		if data, err := f.desktop.ReadFile(out.Path); err != nil || string(data) != v {
			t.Fatal(string(data), err)
		}
	}
	if _, err := f.Copy(c, false, station.VMFileRequest{Guest: q.Guest}); err == nil {
		t.Fatal("quota")
	}
	if f.AddedBytes() != 6 {
		t.Fatal("usage")
	}
	if b, _ := os.ReadFile(filepath.Join(home, "工作", "文件.txt")); string(b) != "123456" {
		t.Fatal(string(b))
	}
	if data, err := f.desktop.ReadFile("成果/文件.txt"); err != nil || len(data) != 0 {
		t.Fatal("old export changed")
	}
	if _, err := f.Copy(c, true, station.VMFileRequest{Path: q.Path, Guest: "/home/dev/.pc/x"}); err == nil {
		t.Fatal("private state")
	}
}

func TestFileCopyNormalizesNilContext(t *testing.T) {
	f, _ := testArea(t, -1)
	q := station.VMFileRequest{Path: "素材/示例.txt", Guest: "/home/dev/工作/文件.txt"}
	if err := f.desktop.WriteFile(q.Path, []byte("nil-context"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := f.Copy(nil, true, q)
	if err != nil || got.Path != q.Guest || got.Bytes != int64(len("nil-context")) {
		t.Fatalf("nil context copy=%+v err=%v", got, err)
	}
}

type cancelReader struct {
	r    *bytes.Reader
	stop context.CancelFunc
}

func (cr cancelReader) Read(b []byte) (int, error) { n, e := cr.r.Read(b); cr.stop(); return n, e }
func TestFileCopyCleanup(t *testing.T) {
	f, _ := testArea(t, -1)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	for i, source := range []string{"abc", "abcde", strings.Repeat("x", 256<<10)} {
		n := int64(4)
		var err error
		if i == 2 {
			_, err = stageCopy(ctx, f.desktop, cancelReader{bytes.NewReader([]byte(source)), stop}, int64(len(source)))
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		} else {
			_, err = stageCopy(ctx, f.desktop, strings.NewReader(source), n)
		}
		if err == nil {
			t.Fatal(i)
		}
		entries, err := os.ReadDir(f.desktop.Name())
		if err != nil || len(entries) != 4 {
			t.Fatal(entries, err)
		}
	}
}
func TestCancelledCopyPreservesPrevious(t *testing.T) {
	f, _ := testArea(t, -1)
	q := station.VMFileRequest{Path: "素材/src", Guest: "/home/dev/dst"}
	if err := f.desktop.WriteFile(q.Path, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.store.root.WriteFile("dst", []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	c, stop := context.WithCancel(context.Background())
	stop()
	if _, e := f.Copy(c, true, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if b, e := f.store.root.ReadFile("dst"); e != nil || string(b) != "previous" {
		t.Fatal(b, e)
	}
}
