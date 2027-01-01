package vmagent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

func TestFolderCheckReportsActualReadCounts(t *testing.T) {
	f := newTestFolder(t, -1)
	wire := bytes.Repeat([]byte("k"), station.InlineBytes+17)
	digest := folderSHA(wire)
	q := proto.PutReq{Path: "素材/进度", Size: int64(len(wire)), Sha256: digest, Xfer: "first"}
	now := time.Unix(1780011000, 0)
	f.now = func() time.Time { now = now.Add(6 * time.Second); return now }
	if _, e := f.put(t.Context(), q); e != nil {
		t.Fatal(e)
	}
	if _, e := f.slice(t.Context(), station.FileSlice{Xfer: q.Xfer, Op: "write", Data: wire, SHA256: digest}); e != nil {
		t.Fatal(e)
	}
	report := func(token, op string) []int64 {
		var counts []int64
		cmd, _ := proto.NewMsg("fixture.folder", 53, station.FileSlice{Xfer: token, Op: op})
		final, e := f.HandleWithProgress(t.Context(), cmd, func(m proto.Msg) error {
			var p proto.Progress
			if m.ID != cmd.ID || m.T != "progress" || m.Decode(&p) != nil {
				return errors.New("wrong progress")
			}
			counts = append(counts, p.Done)
			return nil
		})
		if e != nil || final.T != "reply" || final.ID != cmd.ID {
			t.Fatal(e, final)
		}
		return counts
	}
	if got := report(q.Xfer, "commit"); !slices.Equal(got, []int64{128 << 10, 256 << 10, q.Size}) {
		t.Fatal("commit", got)
	}
	if _, e := f.get(t.Context(), proto.GetReq{Path: q.Path, Xfer: "second"}); e != nil {
		t.Fatal(e)
	}
	if got := report("second", "sum"); !slices.Equal(got, []int64{256 << 10, q.Size}) {
		t.Fatal("sum", got)
	}
}

func TestFolderCheckDropPreventsPublication(t *testing.T) {
	f := newTestFolder(t, -1)
	b := bytes.Repeat([]byte("x"), station.InlineBytes+1)
	q := proto.PutReq{Path: "成果/check", Size: int64(len(b)), Sha256: folderSHA(b), Xfer: "lost"}
	now := time.Unix(1780011000, 0)
	f.now = func() time.Time { now = now.Add(6 * time.Second); return now }
	if _, e := f.put(t.Context(), q); e != nil {
		t.Fatal(e)
	}
	if _, e := f.slice(t.Context(), station.FileSlice{Xfer: q.Xfer, Op: "write", Data: b, SHA256: q.Sha256}); e != nil {
		t.Fatal(e)
	}
	cmd, _ := proto.NewMsg("fixture.folder", 6, station.FileSlice{Xfer: q.Xfer, Op: "commit"})
	calls := 0
	answer, e := f.HandleWithProgress(t.Context(), cmd, func(proto.Msg) error { calls++; return errors.New("closed") })
	if e != nil || answer.T != "error" || calls != 1 {
		t.Fatal(e, answer, calls)
	}
	if _, e = f.desktop.Lstat(q.Path); !os.IsNotExist(e) {
		t.Fatal("published without progress channel", e)
	}
	q.Xfer = "new"
	if grant, e := f.put(t.Context(), q); e != nil || !slices.Equal(grant.Have, [][2]int{{0, 0}}) {
		t.Fatal("did not preserve durable block", grant, e)
	}
}

// digestReader checks context after opening the file. Replace its path at
// that exact point to exercise the old-handle/new-name case deterministically.
type replaceDuringDigest struct {
	context.Context
	replace func()
}

func (c *replaceDuringDigest) Err() error {
	if c.replace != nil {
		fn := c.replace
		c.replace = nil
		fn()
	}
	return c.Context.Err()
}

func TestFolderSameRechecksCurrentName(t *testing.T) {
	f := newTestFolder(t, -1)
	q := proto.PutReq{Path: "素材/data.bin", Size: 3, Data: []byte("old")}
	q.Sha256 = folderSHA(q.Data)
	if _, e := f.put(t.Context(), q); e != nil {
		t.Fatal(e)
	}
	if err := f.desktop.WriteFile("素材/other.bin", []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := &replaceDuringDigest{Context: t.Context(), replace: func() {
		if e := f.desktop.Rename("素材/other.bin", q.Path); e != nil {
			t.Fatal(e)
		}
	}}
	out, e := f.put(ctx, q)
	if !errors.Is(e, errFolderChanged) || out.Same || out.Done {
		t.Fatal("reported replaced file as same", out, e)
	}
	if b, err := f.desktop.ReadFile(q.Path); err != nil || string(b) != "new" {
		t.Fatal("changed replacement", err)
	}
}
