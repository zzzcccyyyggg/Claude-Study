package vmagent

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

func reuseRequest(name string, data []byte) proto.PutReq {
	return proto.PutReq{Path: name, Size: int64(len(data)), Sha256: folderSHA(data), Xfer: "test-" + name}
}

// One full ordinary block, optionally stopping after its durable receipt.
func uploadReuseSource(t *testing.T, f *FolderService, name string, data []byte, commit bool) {
	t.Helper()
	q := reuseRequest(name, data)
	if got, e := f.put(t.Context(), q); e != nil || got.Xfer != q.Xfer || len(got.Have) != 0 {
		t.Fatal("expected a new upload", name, got, e)
	}
	if _, e := f.slice(t.Context(), station.FileSlice{Xfer: q.Xfer, Op: "write", Data: data, SHA256: q.Sha256}); e != nil {
		t.Fatal(e)
	}
	if !commit {
		f.release(q.Xfer)
		return
	}
	if _, e := f.slice(t.Context(), station.FileSlice{Xfer: q.Xfer, Op: "commit"}); e != nil {
		t.Fatal(e)
	}
}

func expectReused(t *testing.T, f *FolderService, q proto.PutReq, from string) {
	t.Helper()
	out, e := f.put(t.Context(), q)
	if e != nil || out.Same || !out.Done || out.From != from || out.Xfer != "" || len(out.Have) > 0 || out.Conns != 0 {
		t.Fatalf("%s: %+v %v, want copy from %q", q.Path, out, e, from)
	}
	got, err := f.desktop.ReadFile(q.Path)
	if err != nil || int64(len(got)) != q.Size || folderSHA(got) != q.Sha256 {
		t.Fatal(q.Path, err)
	}
}

func TestFolderReuseSortedAndRevalidated(t *testing.T) {
	f := newTestFolder(t, -1)
	const first = "素材/A.bin"
	const last = "素材/Z.bin"
	data := bytes.Repeat([]byte("Q"), station.InlineBytes+1)
	uploadReuseSource(t, f, last, data, true)
	expectReused(t, f, reuseRequest(first, data), last)
	expectReused(t, f, reuseRequest("素材/Y.bin", data), first)
	// A stale entry still has the original length AND mtime. Only the
	// content check can distinguish this from the requested file.
	st, err := f.desktop.Stat(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.desktop.WriteFile(first, bytes.Repeat([]byte("X"), len(data)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.desktop.Chtimes(first, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if cur, err := f.desktop.Stat(first); err != nil || cur.ModTime() != st.ModTime() {
		t.Fatal(err, cur)
	}
	expectReused(t, f, reuseRequest("素材/B.bin", data), "素材/Y.bin")
	if err := f.desktop.Remove("素材/B.bin"); err != nil {
		t.Fatal(err)
	}
	// A separate candidate has the original bytes but a newer timestamp.
	if err := f.desktop.Chtimes("素材/Y.bin", st.ModTime(), st.ModTime().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	expectReused(t, f, reuseRequest("成果/C.bin", data), last)
	if err := f.desktop.Remove(last); err != nil {
		t.Fatal(err)
	}
	if _, err := f.remove(t.Context(), "成果/C.bin", false); err != nil {
		t.Fatal(err)
	}
	q := reuseRequest("素材/D.bin", data)
	if out, err := f.put(t.Context(), q); err != nil || out.Xfer != q.Xfer || out.Done || out.From != "" {
		t.Fatal(out, err)
	}
	if _, err := f.desktop.Stat(q.Path); !os.IsNotExist(err) {
		t.Fatal("miss published a file", err)
	}
}

func TestFolderReuseQuotaOverwriteAndInline(t *testing.T) {
	data := bytes.Repeat([]byte("R"), station.InlineBytes+5)
	n := int64(len(data))
	f := newTestFolder(t, 2*n)
	const src = "素材/a.bin"
	const dst = "素材/b.bin"
	uploadReuseSource(t, f, src, data, true)
	uploadReuseSource(t, f, dst, bytes.Repeat([]byte("S"), len(data)), true)
	q := reuseRequest(dst, data)
	if _, err := f.put(t.Context(), q); err != errFolderExists {
		t.Fatal(err)
	}
	q.Force = true
	expectReused(t, f, q, src)
	if f.AddedBytes() != 2*n {
		t.Fatal("wrong overwrite quota", f.AddedBytes())
	}
	q.Path = "成果/过量.bin"
	if _, e := f.put(t.Context(), q); e != errFolderQuota {
		t.Fatal(e)
	}
	if _, e := f.desktop.Stat(q.Path); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	q = proto.PutReq{Path: dst, Data: []byte{}, Sha256: folderSHA(nil), Force: true}
	if out, e := f.put(t.Context(), q); e != nil || !out.Done || out.From != "" || f.AddedBytes() != n {
		t.Fatal(out, e, f.AddedBytes())
	}
	if _, found := f.known[dst]; found {
		t.Fatal("kept a stale record for an empty replacement")
	}
	if out, e := f.put(t.Context(), q); e != nil || !out.Same || out.From != "" {
		t.Fatal(out, e)
	}
	q.Path = "成果/空.bin"
	if out, e := f.put(t.Context(), q); e != nil || !out.Done || out.From != "" {
		t.Fatal(out, e)
	}
	q.Path = "成果/边界.bin"
	q.Size = station.InlineBytes
	q.Data = data[:station.InlineBytes]
	q.Sha256 = folderSHA(q.Data)
	if out, e := f.put(t.Context(), q); e != nil || !out.Done || out.From != "" {
		t.Fatal(out, e)
	}
	if f.AddedBytes() != n+q.Size || len(f.known) != 1 {
		t.Fatal(f.AddedBytes(), f.known)
	}
	for _, tc := range []struct {
		n    int64
		want bool
	}{
		{0, false}, {station.InlineBytes, false}, {station.InlineBytes + 1, true},
		{1 << 30, true}, {1<<30 + 1, false},
	} {
		if copySize(tc.n) != tc.want {
			t.Fatal(tc)
		}
	}
}

func TestFolderReusePartialAndCopyBudget(t *testing.T) {
	data := bytes.Repeat([]byte("D"), station.InlineBytes+1)
	for _, mode := range []string{"success", "deadline", "cancel", "lost_source"} {
		t.Run(mode, func(t *testing.T) {
			f := newTestFolder(t, -1)
			const src = "素材/原件.bin"
			const dest = "成果/续传.bin"
			const other = "成果/其他.bin"
			uploadReuseSource(t, f, dest, data, false)
			uploadReuseSource(t, f, other, data, false)
			uploadReuseSource(t, f, src, data, true)
			q := reuseRequest(dest, data)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			start := time.Now()
			now := start
			triggered := false
			f.now = func() time.Time {
				if !triggered {
					entries, e := fs.ReadDir(f.desktop.FS(), "成果")
					if e != nil {
						t.Fatal(e)
					}
					for _, item := range entries {
						if !station.InternalLeaf(item.Name()) {
							continue
						}
						st, e := item.Info()
						if e != nil {
							t.Fatal(e)
						}
						if st.Size() == 0 {
							continue
						}
						triggered = true
						switch mode {
						case "deadline":
							now = now.Add(8*time.Second + time.Nanosecond)
						case "cancel":
							cancel()
						case "lost_source":
							if err := f.desktop.Remove(src); err != nil {
								t.Fatal(err)
							}
						}
					}
				}
				return now
			}
			got, err := f.put(ctx, q)
			if !triggered {
				t.Fatal("copy did not enter staging")
			}
			switch mode {
			case "success":
				if err != nil || !got.Done || got.From != src || got.Xfer != "" {
					t.Fatal(got, err)
				}
			case "deadline", "lost_source":
				if err != nil || got.Xfer != q.Xfer || !slices.Equal(got.Have, [][2]int{{0, 0}}) {
					t.Fatal(got, err)
				}
				f.release(q.Xfer)
			case "cancel":
				if !errors.Is(err, context.Canceled) || got.Xfer != "" || len(f.running) != 0 {
					t.Fatal(got, err)
				}
			}
			for _, name := range []string{dest, other} {
				for _, ext := range []string{".json", ".part"} {
					_, e := f.parts.Lstat(folderPartKey(name) + ext)
					if mode == "success" && name == dest {
						if !os.IsNotExist(e) {
							t.Fatal("consumed copy retained partial", name, ext, e)
						}
					} else if e != nil {
						t.Fatal("lost partial", name, ext, e)
					}
				}
			}
			list, e := fs.ReadDir(f.desktop.FS(), "成果")
			if e != nil || (mode == "success" && (len(list) != 1 || list[0].Name() != "续传.bin")) || (mode != "success" && len(list) != 0) {
				t.Fatal(list, e)
			}
		})
	}
}
