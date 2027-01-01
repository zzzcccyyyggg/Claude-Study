package vmagent

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

// Exercise the on-disk record, including a new service and transfer ID. The
// synthetic tool label is only ever written to metadata, never to a request.
func TestFolderUploadResumeRecord(t *testing.T) {
	old := []byte("previous content")
	body := bytes.Repeat([]byte("x"), station.InlineBytes+1)
	sha := folderSHA(body)
	for _, tc := range []struct {
		name, tool, done string
		keep, have       bool
	}{
		{"original", "", "[[0,0]]", true, true},
		{"explicit-empty-tool", `""`, "[[0, 0]]", true, true},
		{"missing-done", "", "", true, false},
		{"empty-done", "", "[]", true, false},
		{"null-done", "", "null", true, false},
		{"other-tool", `"foreign-record"`, "[[0,0]]", false, false},
		{"empty-range", "", "[[]]", false, false},
		{"short-range", "", "[[0]]", false, false},
		{"long-range", "", "[[0,0,1]]", false, false},
		{"extra-null", "", "[[0,0,null]]", false, false},
		{"missing-start", "", "[[null,0]]", false, false},
		{"missing-end", "", "[[0,null]]", false, false},
		{"null-range", "", "[null]", false, false},
		{"boolean", "", "[[false,0]]", false, false},
		{"decimal", "", "[[0,0.0]]", false, false},
		{"overlap", "", "[[0,0],[0,0]]", false, false},
		{"reversed", "", "[[1,0]]", false, false},
		{"past-end", "", "[[0,1]]", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f := newTestFolder(t, -1)
			q := proto.PutReq{Path: "素材/续传.bin", Force: true, Size: int64(len(body)), Sha256: sha, Xfer: "first"}
			if _, err := f.put(ctx, proto.PutReq{Path: q.Path, Data: old, Size: int64(len(old)), Sha256: folderSHA(old)}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.put(ctx, q); err != nil {
				t.Fatal(err)
			}
			write := station.FileSlice{Xfer: q.Xfer, Op: "write", Data: body, SHA256: sha}
			if _, err := f.slice(ctx, write); err != nil {
				t.Fatal(err)
			}
			key := f.running[q.Xfer].key
			f.release(q.Xfer)
			raw, err := f.parts.ReadFile(key + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			if tc.tool != "" {
				fields["tool"] = json.RawMessage(tc.tool)
			}
			if tc.done == "" {
				delete(fields, "done")
			} else {
				fields["done"] = json.RawMessage(tc.done)
			}
			raw, err = json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			if err = f.parts.WriteFile(key+".json", raw, 0600); err != nil {
				t.Fatal(err)
			}
			g, err := OpenFolderService(f.FileArea)
			if err != nil {
				t.Fatal(err)
			}
			defer g.Close()
			q.Xfer = "second"
			write.Xfer = q.Xfer
			commit := station.FileSlice{Op: "commit", Xfer: q.Xfer}
			checkTarget := func(want []byte) {
				t.Helper()
				data, err := g.desktop.ReadFile(q.Path)
				if err != nil || !bytes.Equal(data, want) || g.AddedBytes() != int64(len(want)) {
					t.Fatalf("target size=%d, added=%d, want=%d, err=%v", len(data), g.AddedBytes(), len(want), err)
				}
			}
			r, err := g.put(ctx, q)
			if err != nil || r.Xfer != q.Xfer || r.Done || r.Same {
				t.Fatal(r, err)
			}
			checkTarget(old)
			if tc.have && (len(r.Have) != 1 || r.Have[0] != [2]int{0, 0}) || !tc.have && len(r.Have) != 0 {
				t.Fatalf("unexpected have=%v, want completed block=%t", r.Have, tc.have)
			}
			if st, err := g.parts.Lstat(key + ".part"); err != nil || tc.keep && st.Size() != q.Size || !tc.keep && st.Size() != 0 {
				t.Fatalf("staging file keep=%t, got %v, err=%v", tc.keep, st, err)
			}
			if !tc.have {
				_, err = g.slice(ctx, commit)
				if e, ok := err.(*vmproto.Error); !ok || e.Code != "notdone" {
					t.Fatalf("commit before retransmission: %v", err)
				}
				checkTarget(old)
				if tc.tool != "" {
					// A valid chunk digest must not override the whole-file check.
					wrong := bytes.Repeat([]byte("y"), len(body))
					if _, err := g.slice(ctx, station.FileSlice{Op: "write", Xfer: q.Xfer, Data: wrong, SHA256: folderSHA(wrong)}); err != nil {
						t.Fatal(err)
					}
					if _, err := g.slice(ctx, commit); err != errFolderChecksum {
						t.Fatalf("wrong whole-file digest: %v", err)
					}
					checkTarget(old)
					if r, err = g.put(ctx, q); err != nil || r.Xfer != q.Xfer || len(r.Have) != 0 {
						t.Fatal(r, err)
					}
				}
				if _, err := g.slice(ctx, write); err != nil {
					t.Fatal(err)
				}
				checkTarget(old)
			}
			if _, err := g.slice(ctx, commit); err != nil {
				t.Fatal(err)
			}
			checkTarget(body)
			for _, ext := range []string{".part", ".json"} {
				if _, err := g.parts.Lstat(key + ext); !os.IsNotExist(err) {
					t.Fatalf("leftover %s: %v", ext, err)
				}
			}
			if r, err = g.put(ctx, q); err != nil || !r.Same {
				t.Fatal(r, err)
			}
			checkTarget(body)
		})
	}
}

func TestFolderUploadResumeSparse(t *testing.T) {
	ctx := t.Context()
	f := newTestFolder(t, -1)
	body := bytes.Repeat([]byte("a"), 2*station.ChunkSize+3)
	body[station.ChunkSize] = 'b'
	copy(body[2*station.ChunkSize:], "end")
	q := proto.PutReq{Path: "项目/部分完成", Size: int64(len(body)), Sha256: folderSHA(body), Xfer: "start"}
	writeBlock := func(service *FolderService, index int) {
		t.Helper()
		start := index * station.ChunkSize
		block := body[start : start+station.FolderChunk(q.Size, index)]
		sha := folderSHA(block)
		for pos := 0; pos < len(block); pos += station.FileFrame {
			data := block[pos:min(pos+station.FileFrame, len(block))]
			_, err := service.slice(ctx, station.FileSlice{Op: "write", Xfer: q.Xfer, Index: index, Data: data, Offset: int64(pos), SHA256: sha})
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := f.put(ctx, q); err != nil {
		t.Fatal(err)
	}
	writeBlock(f, 2)
	writeBlock(f, 0)
	f.release(q.Xfer)
	g, err := OpenFolderService(f.FileArea)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	q.Xfer = "finish"
	r, err := g.put(ctx, q)
	if err != nil || len(r.Have) != 2 || r.Have[0] != [2]int{0, 0} || r.Have[1] != [2]int{2, 2} {
		t.Fatal(r, err)
	}
	writeBlock(g, 1)
	if _, err := g.slice(ctx, station.FileSlice{Op: "commit", Xfer: q.Xfer}); err != nil {
		t.Fatal(err)
	}
	if got, err := g.desktop.ReadFile(q.Path); err != nil || !bytes.Equal(got, body) || g.AddedBytes() != q.Size {
		t.Fatalf("resumed target size=%d, added=%d, err=%v", len(got), g.AddedBytes(), err)
	}
}
