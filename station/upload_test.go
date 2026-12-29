package station

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"testing"
	"wscompute/vmproto"
)

func TestUploadPlan(t *testing.T) {
	for _, c := range []struct {
		size                int64
		blocks, last, lanes int
	}{
		{1, 1, 1, 1}, {ChunkSize, 1, ChunkSize, 1}, {ChunkSize + 1, 2, 1, 2},
		{3 * ChunkSize, 3, ChunkSize, 3}, {3*ChunkSize + 1, 4, 1, 4},
		{vmproto.MaxSyncFile, 256, ChunkSize, 4},
	} {
		if Blocks(c.size) != c.blocks || Connections(c.blocks) != c.lanes || ChunkLength(c.size, c.blocks-1) != c.last ||
			ChunkLength(c.size, c.blocks) != 0 || ChunkLength(c.size, -1) != 0 {
			t.Fatal(c)
		}
	}
	if Blocks(vmproto.MaxSyncFile+1) != 0 || Blocks(0) != 0 || Connections(0) != 1 {
		t.Fatal("file bounds")
	}
	for _, size := range []int64{0, vmproto.MaxSyncInline, vmproto.MaxSyncFile + 1} {
		if u, err := NewProjectUpload(t.TempDir(), size, fmt.Sprintf("%064x", 0)); err == nil {
			u.Close()
			t.Fatal(size)
		}
	}
}
func staged(t *testing.T, p []byte) *ProjectUpload {
	t.Helper()
	u, err := NewProjectUpload(t.TempDir(), int64(len(p)), fmt.Sprintf("%x", sha256.Sum256(p)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := u.Close(); err != nil {
			t.Error(err)
		}
	})
	return u
}
func TestUnorderedChunks(t *testing.T) {
	p := append(bytes.Repeat([]byte{7}, ChunkSize), []byte("end")...)
	u := staged(t, p)
	name := u.file.Name()
	if err := u.Put(1, p[ChunkSize:]); err != nil {
		t.Fatal(err)
	}
	if err := u.Put(1, p[ChunkSize:]); err != nil {
		t.Fatal("repeat", err)
	}
	if u.Put(1, []byte("bad")) == nil || u.Put(0, []byte("x")) == nil || u.Put(-1, nil) == nil {
		t.Fatal("invalid chunks")
	}
	count, off := 0, 0
	consume := func(at int64, b []byte, final bool) error {
		count++
		stop := min(off+vmproto.MaxSyncInline, len(p))
		if int64(off) != at || !bytes.Equal(b, p[off:stop]) || final != (stop == len(p)) {
			t.Fatal(at, len(b), final)
		}
		off = stop
		return nil
	}
	if u.Deliver(consume) == nil || count != 0 {
		t.Fatal("premature delivery")
	}
	if err := u.Put(0, p[:ChunkSize]); err != nil {
		t.Fatal(err)
	}
	if err := u.Deliver(consume); err != nil || count != 43 || off != len(p) {
		t.Fatal(err, count, off)
	}
	if u.Deliver(consume) == nil || u.Put(1, p[ChunkSize:]) == nil {
		t.Fatal("reopened")
	}
	if err := u.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatal("temporary file", err)
	}
}
func TestCheckBeforeDelivery(t *testing.T) {
	p := make([]byte, 2*vmproto.MaxSyncInline)
	u := staged(t, p)
	p[8] = 1
	if err := u.Put(0, p); err != nil {
		t.Fatal(err)
	}
	if u.Deliver(func(int64, []byte, bool) error { t.Fatal("corrupt data escaped"); return nil }) == nil {
		t.Fatal("missing failure")
	}
}
func TestExactFrameAndReceiverError(t *testing.T) {
	p := make([]byte, 2*vmproto.MaxSyncInline)
	for _, fail := range []bool{true, false} {
		u := staged(t, p)
		if err := u.Put(0, p); err != nil {
			t.Fatal(err)
		}
		n := 0
		stop := errors.New("receiver closed")
		err := u.Deliver(func(off int64, b []byte, last bool) error {
			n++
			if len(b) != vmproto.MaxSyncInline || last != (n == 2) {
				t.Fatal(n, len(b), last)
			}
			if fail {
				return stop
			}
			return nil
		})
		if fail && (n != 1 || !errors.Is(err, stop)) || !fail && (n != 2 || err != nil) {
			t.Fatal(n, err)
		}
	}
}
