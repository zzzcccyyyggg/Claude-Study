package gate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

// Hold back every first frame until three distinct lanes have outstanding
// writes. The real guest then completes the outer blocks, rejects the
// middle block's bad digest, and advertises two disjoint resume intervals.
func TestLocalFolderParallelUploadResume(t *testing.T) {
	root := t.TempDir()
	disk, err := vmagent.OpenDiskProjects(root)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	area, err := vmagent.OpenFileArea(disk, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer area.Close()
	guest, err := vmagent.OpenFolderService(area)
	if err != nil {
		t.Fatal(err)
	}
	defer guest.Close()
	c, peer := testControlPeer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	peer.SetDeadline(time.Now().Add(50 * time.Second))
	data := make([]byte, 2*station.ChunkSize+137)
	_, _ = rand.NewChaCha8([32]byte{4}).Read(data[:station.ChunkSize])
	copy(data[2*station.ChunkSize:], []byte("last-block"))
	const path = "素材/合成.txt"
	output := filepath.Join(root, vmagent.DesktopDir, path)
	handle := func(kind string, id uint64, body any) proto.Msg {
		t.Helper()
		req, err := proto.NewMsg(kind, id, body)
		if err != nil {
			t.Fatal(err)
		}
		reply, err := guest.Handle(ctx, req)
		if err != nil || proto.WriteMsg(peer, reply) != nil {
			t.Fatal("guest exchange", kind, err)
		}
		return reply
	}
	register := func() (string, proto.PutReply, <-chan localPutResult) {
		t.Helper()
		token, id, out := startLocalTestPut(t, ctx, c.replay, peer, data)
		reply := handle("put", id, proto.PutReq{Xfer: token, Path: path, Size: int64(len(data)), Sha256: fmt.Sprintf("%x", sha256.Sum256(data))})
		var put proto.PutReply
		if reply.T != "reply" || reply.Decode(&put) != nil {
			t.Fatal("bad put reply", reply.T)
		}
		return token, put, out
	}
	type frame struct {
		id   uint64
		part station.FileSlice
	}
	first := func(token string) frame {
		t.Helper()
		id, p := localTestSlice(t, peer, token, "write")
		if p.Offset != 0 || p.Index < 0 || p.Index > 2 {
			t.Fatal("invalid first frame", p.Index, p.Offset)
		}
		return frame{id, p}
	}
	writeBlock := func(head frame, corrupt bool) {
		t.Helper()
		p, id := head.part, head.id
		index, token := p.Index, p.Xfer
		offset := 0
		block := data[index*station.ChunkSize:][:station.FolderChunk(int64(len(data)), index)]
		for {
			if p.Index != index || p.Offset != int64(offset) || len(p.Data) != min(station.FileFrame, len(block)-offset) ||
				!bytes.Equal(p.Data, block[offset:offset+len(p.Data)]) {
				t.Fatal("wrong data frame", index, offset)
			}
			offset += len(p.Data)
			last := offset == len(block)
			if last {
				if p.SHA256 != fmt.Sprintf("%x", sha256.Sum256(block)) {
					t.Fatal("missing block digest")
				}
				if corrupt {
					p.SHA256 = "invalid"
				}
			} else if p.SHA256 != "" {
				t.Fatal("premature digest")
			}
			reply := handle("fixture.folder", id, p)
			if (reply.T == "error") != (last && corrupt) {
				t.Fatal("unexpected guest result", index, offset, reply.T)
			}
			if last {
				return
			}
			id, p = localTestSlice(t, peer, token, "write")
		}
	}
	finish := func(token string, out <-chan localPutResult) localPutResult {
		t.Helper()
		id, p := localTestSlice(t, peer, token, "release")
		handle("fixture.folder", id, p)
		select {
		case r := <-out:
			c.replay.transfers.mu.Lock()
			defer c.replay.transfers.mu.Unlock()
			if len(c.replay.transfers.slots) != 0 {
				t.Fatal("transfer still registered")
			}
			return r
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return localPutResult{}
	}
	token, meta, out := register()
	if len(meta.Have) != 0 || meta.Conns != 3 {
		t.Fatal(meta)
	}
	var frames [3]frame
	for range frames {
		f := first(token)
		if frames[f.part.Index].id != 0 {
			t.Fatal("lane duplicated a block")
		}
		frames[f.part.Index] = f
	}
	writeBlock(frames[2], false)
	writeBlock(frames[0], false)
	writeBlock(frames[1], true)
	failed := finish(token, out)
	if failed.err == nil || errors.Is(failed.err, ErrLocalStreamsBroken) || !slices.Equal(failed.trace,
		[]string{"put", "xfer.pc", "xfer.pc", "xfer.pc", "chunk", "chunk", "chunk"}) || c.replay.LocalStatus().LastXfer != nil {
		t.Fatal(failed)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatal("published a partial file", err)
	}

	next, meta, out := register()
	if next == token || meta.Conns != 1 || !slices.Equal(meta.Have, [][2]int{{0, 0}, {2, 2}}) {
		t.Fatal("bad resume registration", meta)
	}
	retry := first(next)
	if retry.part.Index != 1 {
		t.Fatal("resent a verified block")
	}
	writeBlock(retry, false)
	id, commit := localTestSlice(t, peer, next, "commit")
	if handle("fixture.folder", id, commit).T != "reply" {
		t.Fatal("commit failed")
	}
	resumed := finish(next, out)
	if resumed.err != nil || !slices.Equal(resumed.trace, []string{"put", "xfer.pc", "chunk", "commit"}) {
		t.Fatal(resumed)
	}
	if got, e := os.ReadFile(output); e != nil || !bytes.Equal(got, data) {
		t.Fatal("installed bytes mismatch", e)
	}
	if x := c.replay.LocalStatus().LastXfer; x == nil || x.Kind != "put" || x.Bytes != int64(len(data)) {
		t.Fatal(x)
	}
	_, reuse, out := register()
	if !reuse.Same {
		t.Fatal("identical file not reused")
	}
	select {
	case r := <-out:
		if r.err != nil || !slices.Equal(r.trace, []string{"put"}) {
			t.Fatal(r)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

// Simulate loss on the private PC side only. A worker still handling the
// other block may take over, but a rejected block must abort every lane.
func TestLocalFolderStreamFailures(t *testing.T) {
	for _, mode := range []string{"handoff", "fatal", "all-lost", "commit-lost", "complete", "cancel", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			c, peer := testControlPeer(t)
			c.delivery = &policyDelivery{}
			c.delivery.published(proto.Policy{Allowed: []string{"task"}})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			lanes := 2
			missing := []int{0, 1, 2}
			if mode == "complete" {
				missing = nil
				lanes = 4
			}
			token, err := c.replay.transfers.newXfer(uploadRequest{ID: "素材/合成.txt", Size: 2*station.ChunkSize + 3, lanes: lanes, folder: "put"}, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			var count atomic.Int32
			opened := make(chan struct{})
			c.emit = func(e Traffic) {
				if e.Request == "xfer.pc" && count.Add(1) == int32(lanes) {
					close(opened)
				}
			}
			ready := func(ctx context.Context) error {
				select {
				case <-opened:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			closed := make(chan net.Conn, 1)
			var attempts [3]atomic.Int32
			var survivor net.Conn
			fatal := errors.New("分块校验失败")
			work := func(ctx context.Context, conn net.Conn, i int) error {
				if err := ready(ctx); err != nil {
					return err
				}
				n := attempts[i].Add(1)
				switch mode {
				case "handoff":
					if i == 0 && n == 1 {
						closed <- conn
						return io.ErrClosedPipe
					}
					if i == 1 {
						survivor = conn
						// The scheduler queues block 0 before closing this
						// connection. Waiting for EOF removes any timing race.
						failed := <-closed
						if _, err := failed.Read(make([]byte, 1)); err == nil {
							return fatal
						}
					}
					if i == 2 && attempts[0].Load() != 1 {
						return fatal
					}
					if i == 0 && attempts[2].Load() != 1 {
						return fatal
					}
				case "fatal":
					if i == 0 {
						return fatal
					}
					<-ctx.Done()
					return ctx.Err()
				case "all-lost":
					return io.EOF
				case "cancel":
					cancel()
					return io.ErrClosedPipe
				case "revoked":
					c.delivery.published(proto.Policy{})
				}
				return nil
			}
			out := make(chan localPutResult, 1)
			go func() {
				var trace []string
				finish := func(ctx context.Context, c net.Conn) error {
					if err := ready(ctx); err != nil {
						return err
					}
					trace = append(trace, "commit")
					if mode == "handoff" && survivor != c {
						return fatal
					}
					if mode == "commit-lost" {
						return io.ErrUnexpectedEOF
					}
					return nil
				}
				err := c.replay.runLocalStreams(ctx, token, lanes, missing, "chunk", &trace, work, finish)
				out <- localPutResult{trace, err}
			}()
			r := finishLocalTestPut(t, c.replay, peer, token, out)
			if !slices.Equal(r.trace[:lanes], slices.Repeat([]string{"xfer.pc"}, lanes)) ||
				int(count.Load()) != lanes || !slices.Equal(missing, []int{0, 1, 2}) && mode != "complete" {
				t.Fatal(r)
			}
			committed := slices.Contains(r.trace, "commit")
			switch mode {
			case "handoff":
				if r.err != nil || !slices.Equal(r.trace[lanes:], []string{"chunk", "chunk", "chunk", "chunk", "commit"}) ||
					attempts[0].Load() != 2 || attempts[1].Load() != 1 || attempts[2].Load() != 1 {
					t.Fatal(r)
				}
			case "complete":
				if r.err != nil || !slices.Equal(r.trace[lanes:], []string{"commit"}) {
					t.Fatal(r)
				}
			case "fatal":
				if !errors.Is(r.err, fatal) || committed || attempts[0].Load() != 1 {
					t.Fatal(r)
				}
			case "cancel":
				if !errors.Is(r.err, context.Canceled) || committed {
					t.Fatal(r)
				}
			case "revoked":
				if r.err == nil || errors.Is(r.err, ErrLocalStreamsBroken) || committed {
					t.Fatal(r)
				}
			case "all-lost":
				if !errors.Is(r.err, ErrLocalStreamsBroken) || committed || len(r.trace) != lanes+lanes {
					t.Fatal(r)
				}
			case "commit-lost":
				if !errors.Is(r.err, io.ErrUnexpectedEOF) || !slices.Equal(r.trace[lanes:], []string{"chunk", "chunk", "chunk", "commit"}) {
					t.Fatal(r)
				}
			}
		})
	}
}

func TestLocalFolderInvalidResumeTable(t *testing.T) {
	for _, have := range []any{
		[][]int{{}}, [][]int{{0}}, [][]int{{0, 0, 0}}, [][]int{{1, 0}},
		[][]int{{-1, 0}}, [][]int{{0, 1}, {1, 1}}, [][]int{{0, 2}}, [][]any{{0, nil}},
	} {
		reply, err := proto.NewMsg("reply", 1, map[string]any{"xfer": "test", "conns": 1, "chunk": station.ChunkSize, "have": have})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err = localUploadPlan(reply, station.ChunkSize+1); err == nil {
			t.Fatal("invalid table accepted", have)
		}
	}
}
