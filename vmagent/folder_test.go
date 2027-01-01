package vmagent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

func newTestFolder(t *testing.T, quota int64) *FolderService {
	t.Helper()
	a, _ := testArea(t, quota)
	f, e := OpenFolderService(a)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { f.Close() })
	return f
}
func folderSHA(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func TestFolderQuotaConflictAndPath(t *testing.T) {
	f := newTestFolder(t, 4)
	ctx := context.Background()
	q := proto.PutReq{Path: "素材/书/本.txt", Size: 3, Data: []byte("abc"), Sha256: folderSHA([]byte("bad"))}
	if _, e := f.put(ctx, q); e != errFolderChecksum {
		t.Fatal(e)
	}
	if _, e := f.desktop.Lstat("素材/书"); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	q.Sha256 = folderSHA(q.Data)
	if r, e := f.put(ctx, q); e != nil || !r.Done || f.AddedBytes() != 3 {
		t.Fatal(r, e)
	}
	if r, e := f.put(ctx, q); e != nil || !r.Same {
		t.Fatal(r, e)
	}
	original := q.Path
	q.Path = "成果/新"
	if _, e := f.put(ctx, q); e != errFolderQuota {
		t.Fatal(e)
	}
	q.Path = original
	q.Data = []byte("abcd")
	q.Size = 4
	q.Sha256 = folderSHA(q.Data)
	if _, e := f.put(ctx, q); e != errFolderExists {
		t.Fatal(e)
	}
	q.Force = true
	if _, e := f.put(ctx, q); e != nil || f.AddedBytes() != 4 {
		t.Fatal(e)
	}
	if _, e := f.remove(ctx, "素材", true); e != errFolderProtected {
		t.Fatal(e)
	}
	if _, e := f.move(station.MoveReq{From: "素材/书", To: "素材/书/x"}); e == nil {
		t.Fatal("nested rename")
	}
	if r, e := f.remove(ctx, "素材/书", true); e != nil || r.Removed != 2 || f.AddedBytes() != 0 {
		t.Fatal(r, e)
	}
	m, _ := proto.NewMsg("rm", 5, station.PathReq{Path: "素材/书/无"})
	a, e := f.Handle(ctx, m)
	var b proto.ErrorBody
	if e != nil || a.T != "error" || a.Decode(&b) != nil || b.Code != "notfound" {
		t.Fatal(e, b)
	}
}

func TestFolderRejectsZeroIDOutsideInternalTransfer(t *testing.T) {
	f := newTestFolder(t, -1)
	m, err := proto.NewMsg("ls", 0, station.PathReq{Path: "素材"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := f.Handle(t.Context(), m)
	var body proto.ErrorBody
	if err != nil || out.T != "error" || out.ID != 0 || out.Decode(&body) != nil || body.Code != "badrequest" {
		t.Fatalf("zero-ID folder request accepted: out=%#v err=%v body=%#v", out, err, body)
	}
}

func TestFolderRestartAndChecksum(t *testing.T) {
	ctx := context.Background()
	f := newTestFolder(t, -1)
	b := bytes.Repeat([]byte{61}, station.InlineBytes+1)
	sha := folderSHA(b)
	q := proto.PutReq{Path: "项目/分块", Size: int64(len(b)), Sha256: sha, Xfer: "test"}
	if _, err := f.put(ctx, q); err != nil {
		t.Fatal(err)
	}
	if _, err := f.remove(ctx, "项目/分块", false); err != errFolderBusy {
		t.Fatal(err)
	}
	s := station.FileSlice{Xfer: q.Xfer, Op: "write", SHA256: strings.Repeat("0", 64), Data: b}
	if _, err := f.slice(ctx, s); err != errFolderChunk {
		t.Fatal(err)
	}
	commit := station.FileSlice{Xfer: q.Xfer, Op: "commit"}
	if _, err := f.slice(ctx, commit); err == nil {
		t.Fatal("incomplete commit")
	}
	s.SHA256 = sha
	if _, err := f.slice(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err := f.desktop.Lstat(q.Path); !os.IsNotExist(err) {
		t.Fatal("early publication", err)
	}
	f.release(q.Xfer)
	g, err := OpenFolderService(f.FileArea)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	r, err := g.put(ctx, q)
	if err != nil || len(r.Have) != 1 || r.Have[0] != [2]int{0, 0} {
		t.Fatal(err, r)
	}
	if _, err = g.running[q.Xfer].file.WriteAt([]byte("!"), 5); err != nil {
		t.Fatal(err)
	}
	if _, err = g.slice(ctx, commit); err != errFolderChecksum {
		t.Fatal(err)
	}
	if r, err = g.put(ctx, q); err != nil || len(r.Have) != 0 {
		t.Fatal(err, r)
	}
	if _, err = g.slice(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err = g.slice(ctx, commit); err != nil {
		t.Fatal(err)
	}
	if _, err = g.get(ctx, proto.GetReq{Path: q.Path, Xfer: "b"}); err != nil {
		t.Fatal(err)
	}
	if err := g.desktop.WriteFile(q.Path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = g.slice(ctx, station.FileSlice{Op: "sum", Xfer: "b"}); err != errFolderChanged {
		t.Fatal(err)
	}
}
func TestFolderExpiry(t *testing.T) {
	f := newTestFolder(t, -1)
	now := time.Now()
	f.now = func() time.Time { return now }
	q := proto.PutReq{Path: "项目/半成品", Size: 1 << 20, Sha256: strings.Repeat("a", 64), Xfer: "1"}
	if _, e := f.put(context.Background(), q); e != nil {
		t.Fatal(e)
	}
	key := f.running["1"].key
	if e := f.parts.WriteFile("unrelated.json", []byte("{}"), 0600); e != nil {
		t.Fatal(e)
	}
	now = now.Add(time.Minute)
	f.expire()
	if len(f.running) != 0 {
		t.Fatal("attach timeout")
	}
	if _, e := f.parts.Stat(key + ".json"); e != nil {
		t.Fatal(e)
	}
	now = now.Add(partialLifetime)
	f.expire()
	for _, s := range []string{".json", ".part"} {
		if _, e := f.parts.Stat(key + s); !os.IsNotExist(e) {
			t.Fatal(e)
		}
	}
	if _, e := f.parts.Stat("unrelated.json"); e != nil {
		t.Fatal(e)
	}
}

func TestRevokedFolderOperationCannotPublish(t *testing.T) {
	f := newTestFolder(t, -1)
	payload := []byte("isolated")
	m, err := proto.NewMsg("put", 34, proto.PutReq{Path: "素材/expired.txt", Size: int64(len(payload)), Data: payload, Sha256: folderSHA(payload)})
	if err != nil {
		t.Fatal(err)
	}
	f.lane <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan proto.Msg, 1)
	go func() { out, _ := f.Handle(ctx, m); done <- out }()
	cancel()
	<-f.lane
	select {
	case out := <-done:
		if out.T != "error" || out.ID != 34 {
			t.Fatal(out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stale request retained")
	}
	if _, err = f.desktop.Lstat("素材/expired.txt"); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if out, err := f.Handle(t.Context(), m); err != nil || out.T != "reply" {
		t.Fatal(out, err)
	}
}
