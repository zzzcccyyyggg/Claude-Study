package vmagent

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"wscompute/proto"
	"wscompute/station"
)

func TestFolderRetryAfterLostAck(t *testing.T) {
	f := newTestFolder(t, -1)
	body := bytes.Repeat([]byte("01234567"), station.FileFrame/8+5)
	q := proto.PutReq{Path: "素材/断点", Size: int64(len(body)), Sha256: folderSHA(body), Xfer: "retry"}
	if _, err := f.put(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	send := func(p station.FileSlice) error { _, e := f.slice(t.Context(), p); return e }
	first := station.FileSlice{Xfer: q.Xfer, Op: "write", Data: body[:station.FileFrame]}
	last := station.FileSlice{Xfer: q.Xfer, Op: "write", Data: body[station.FileFrame:], Offset: station.FileFrame, SHA256: q.Sha256}
	for _, part := range []station.FileSlice{first, last} {
		if e := send(part); e != nil {
			t.Fatal(e)
		}
	}
	x := f.running[q.Xfer]
	a, e := x.file.Stat()
	if e != nil {
		t.Fatal(e)
	}
	record, e := f.parts.Lstat(x.key + ".json")
	if e != nil {
		t.Fatal(e)
	}
	bad := first
	bad.Data = bytes.Clone(first.Data)
	bad.Data[50] ^= 1
	badHash := last
	badHash.SHA256 = strings.Repeat("0", 64)
	if send(bad) != errFolderChunk || send(last) != errFolderChunk || send(first) != nil || send(badHash) != errFolderChunk {
		t.Fatal("accepted a conflicting replay")
	}
	if send(first) != nil || send(last) != nil {
		t.Fatal("lost acknowledgement not recovered")
	}
	b, _ := x.file.Stat()
	r, _ := f.parts.Lstat(x.key + ".json")
	if !unchanged(a, b) || !unchanged(record, r) || !x.done[0] || len(x.next) != 0 {
		t.Fatal("duplicate rewrote staging or resume state")
	}
	if err := send(station.FileSlice{Xfer: q.Xfer, Op: "commit"}); err != nil {
		t.Fatal(err)
	}
	got, e := f.desktop.ReadFile(q.Path)
	if e != nil || !bytes.Equal(got, body) || f.AddedBytes() != q.Size {
		t.Fatal("published wrong body or quota", e)
	}
	if e := send(last); e == nil {
		t.Fatal("accepted after transfer closed")
	}
}

func TestFolderResumePrivateFiles(t *testing.T) {
	f := newTestFolder(t, -1)
	b := bytes.Repeat([]byte{7}, station.InlineBytes+1)
	q := proto.PutReq{Path: "素材/重传", Size: int64(len(b)), Sha256: folderSHA(b), Xfer: "part"}
	if _, e := f.put(t.Context(), q); e != nil {
		t.Fatal(e)
	}
	x := f.running[q.Xfer]
	key := x.key
	f.release(q.Xfer)
	if e := f.parts.Link(key+".part", "other"); e != nil {
		t.Fatal(e)
	}
	if _, e := f.put(t.Context(), q); e == nil {
		t.Fatal("reused shared staging file")
	}
	if e := f.parts.Remove("other"); e != nil {
		t.Fatal(e)
	}
	if e := f.parts.Link(key+".json", "other"); e != nil {
		t.Fatal(e)
	}
	if _, e := f.put(t.Context(), q); e == nil {
		t.Fatal("reused shared manifest")
	}
	if e := f.parts.Remove("other"); e != nil {
		t.Fatal(e)
	}
	if e := f.parts.WriteFile(key+".json.tmp", []byte("retain"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := f.put(t.Context(), q); e != nil {
		t.Fatal(e)
	}
	if got, e := f.parts.ReadFile(key + ".json.tmp"); e != nil || string(got) != "retain" {
		t.Fatal("touched unrelated file", e)
	}
	if _, e := f.desktop.Lstat(q.Path); !os.IsNotExist(e) {
		t.Fatal("published incomplete file", e)
	}
}
