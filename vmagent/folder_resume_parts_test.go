package vmagent

import (
	"bytes"
	"os"
	"slices"
	"testing"
	"wscompute/proto"
	"wscompute/station"
)

// Leave the manifest byte-for-byte intact between services. Size can rule
// out missing bytes at registration, but it cannot certify the file content.
func TestFolderUploadResumeParts(t *testing.T) {
	const chunk = station.ChunkSize
	const size = chunk + 3
	old := []byte("old")
	body := bytes.Repeat([]byte("e"), size)
	copy(body[chunk:], "246")
	sha := folderSHA(body)
	first := [][2]int{{0, 0}}
	full := [][2]int{{0, 1}}

	type changePart func(*testing.T, *os.Root, string)
	resize := func(lengths ...int64) changePart {
		return func(t *testing.T, root *os.Root, name string) {
			t.Helper()
			f, err := root.OpenFile(name, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range lengths {
				if err := f.Truncate(n); err != nil {
					f.Close()
					t.Fatal(err)
				}
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
	remove := func(t *testing.T, root *os.Root, name string) {
		t.Helper()
		if err := root.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	replace := func(t *testing.T, root *os.Root, name string) {
		t.Helper()
		remove(t, root, name)
		if err := root.WriteFile(name, bytes.Repeat([]byte("r"), size), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name                 string
		change               changePart
		want                 [][2]int
		firstOnly, badDigest bool
	}{
		{name: "original", want: full},
		{name: "missing", change: remove},
		{name: "empty", change: resize(0)},
		{name: "before-first-end", change: resize(chunk - 1)},
		{name: "exact-first-end", change: resize(chunk), want: first},
		{name: "one-tail-byte-missing", change: resize(size - 1), want: first},
		{name: "overlong", change: resize(size + 1)},
		{name: "extended-incomplete", change: resize(size), want: first, firstOnly: true},
		{name: "regrown", change: resize(chunk, size), want: full, badDigest: true},
		{name: "same-size-replacement", change: replace, want: full, badDigest: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f := newTestFolder(t, -1)
			q := proto.PutReq{Path: "素材/续传长度", Size: size, Sha256: sha, Xfer: "start", Force: true}
			if _, err := f.put(ctx, proto.PutReq{Path: q.Path, Size: int64(len(old)), Sha256: folderSHA(old), Data: old}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.put(ctx, q); err != nil {
				t.Fatal(err)
			}
			writeBlock := func(target *FolderService, index int) {
				t.Helper()
				block := body[index*chunk : min(size, (index+1)*chunk)]
				digest := folderSHA(block)
				for pos := 0; pos < len(block); pos += station.FileFrame {
					data := block[pos:min(len(block), pos+station.FileFrame)]
					if _, err := target.slice(ctx, station.FileSlice{Op: "write", Xfer: q.Xfer, Index: index, Offset: int64(pos), Data: data, SHA256: digest}); err != nil {
						t.Fatal(err)
					}
				}
			}
			writeBlock(f, 0)
			if !tc.firstOnly {
				writeBlock(f, 1)
			}
			key := f.running[q.Xfer].key
			f.release(q.Xfer)
			record, err := f.parts.ReadFile(key + ".json")
			if err != nil {
				t.Fatal(err)
			}
			if tc.change != nil {
				tc.change(t, f.parts, key+".part")
			}
			if after, err := f.parts.ReadFile(key + ".json"); err != nil || !bytes.Equal(after, record) {
				t.Fatalf("unexpected metadata change: %v", err)
			}
			g, err := OpenFolderService(f.FileArea)
			if err != nil {
				t.Fatal(err)
			}
			defer g.Close()
			checkTarget := func(expected []byte) {
				t.Helper()
				data, err := g.desktop.ReadFile(q.Path)
				if err != nil || !bytes.Equal(data, expected) || g.AddedBytes() != int64(len(expected)) {
					t.Fatalf("target size=%d, added=%d, want=%d, err=%v", len(data), g.AddedBytes(), len(expected), err)
				}
			}
			checkClean := func() {
				t.Helper()
				for _, ext := range []string{".part", ".json"} {
					if _, err := g.parts.Lstat(key + ext); !os.IsNotExist(err) {
						t.Fatalf("leftover %s: %v", ext, err)
					}
				}
			}
			commit := func() error {
				_, err := g.slice(ctx, station.FileSlice{Op: "commit", Xfer: q.Xfer})
				return err
			}
			q.Xfer = "recover"
			grant, err := g.put(ctx, q)
			if err != nil || grant.Xfer != q.Xfer || !slices.Equal(grant.Have, tc.want) {
				t.Fatalf("grant=%+v, want have=%v, err=%v", grant, tc.want, err)
			}
			checkTarget(old)
			if tc.badDigest {
				if err := commit(); err != errFolderChecksum {
					t.Fatalf("damaged part: %v", err)
				}
				checkTarget(old)
				checkClean()
				q.Xfer = "retry"
				grant, err = g.put(ctx, q)
				if err != nil || grant.Xfer != q.Xfer || len(grant.Have) != 0 {
					t.Fatal(grant, err)
				}
			}
			have := make([]bool, 2)
			if err := station.ExpandRanges(grant.Have, have); err != nil {
				t.Fatal(err)
			}
			for index, ok := range have {
				if !ok {
					writeBlock(g, index)
				}
			}
			checkTarget(old)
			if err := commit(); err != nil {
				t.Fatal(err)
			}
			checkTarget(body)
			checkClean()
		})
	}
}
