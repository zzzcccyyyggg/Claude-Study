package gate

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

// Use the actual station file service. Each successful resume has to
// rediscover progress from a new grant after all old lanes have closed.
func TestLocalFolderUploadProgress(t *testing.T) {
	base := t.TempDir()
	disk, err := vmagent.OpenDiskProjects(base)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	area, err := vmagent.OpenFileArea(disk, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer area.Close()
	service, err := vmagent.OpenFolderService(area)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	c, peer := testControlPeer(t)
	r := c.replay
	r.control = nil
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	peer.SetDeadline(time.Now().Add(45 * time.Second))
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer peer.Close()
		for {
			req, err := proto.ReadMsg(peer)
			if err != nil {
				return
			}
			reply, err := service.Handle(ctx, req)
			if err != nil || proto.WriteMsg(peer, reply) != nil {
				return
			}
		}
	}()
	defer func() { peer.Close(); <-done }()
	const path = "素材/上传断点.txt"
	file := filepath.Join(base, vmagent.DesktopDir, path)
	src := make([]byte, 2*station.ChunkSize+137)
	src[0], src[station.ChunkSize], src[len(src)-1] = 1, 2, 3
	check := func(id uint64, interrupt bool, want UploadProgress, steps ...string) {
		t.Helper()
		trace, progress, err := r.PutLocalBlocksProgress(ctx, id, path, src, interrupt)
		checkDownloadIdle(t, r)
		if !slices.Equal(trace, steps) || progress != want {
			t.Fatal(id, trace, progress, err)
		}
		if want.Resumable {
			if !errors.Is(err, ErrUploadInterrupted) || r.LocalStatus().LastXfer != nil {
				t.Fatal("interruption", err)
			}
			if _, e := os.Stat(file); !errors.Is(e, os.ErrNotExist) {
				t.Fatal("partial file made visible", e)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if got, e := os.ReadFile(file); e != nil || !bytes.Equal(got, src) {
			t.Fatal("committed bytes mismatch", e)
		}
	}
	check(1, true, UploadProgress{0, 1, station.ChunkSize, true}, "put", "xfer.pc", "xfer.pc", "xfer.pc", "chunk")
	check(2, true, UploadProgress{1, 2, 2 * station.ChunkSize, true}, "put", "xfer.pc", "xfer.pc", "chunk")
	n := int64(len(src))
	check(3, true, UploadProgress{2, 3, n, true}, "put", "xfer.pc", "chunk")
	check(4, true, UploadProgress{3, 3, n, false}, "put", "xfer.pc", "commit")
	check(5, true, UploadProgress{3, 3, n, false}, "put")
	if stat := r.LocalStatus().LastXfer; stat == nil || stat.Kind != "put" || stat.Bytes != n {
		t.Fatal(stat)
	}

	// A normal upload must still be free to advance all lanes and count
	// each acknowledgment exactly once, even when the short tail wins.
	src[0]++
	trace, progress, err := r.PutLocalBlocksProgress(ctx, 6, "素材/并发.txt", src, false)
	if err != nil || progress != (UploadProgress{0, 3, n, false}) || !slices.Equal(trace,
		[]string{"put", "xfer.pc", "xfer.pc", "xfer.pc", "chunk", "chunk", "chunk", "commit"}) {
		t.Fatal(trace, progress, err)
	}
	checkDownloadIdle(t, r)
}

func TestLocalFolderUploadProgressFailures(t *testing.T) {
	for _, mode := range []string{
		"offline", "all-lost", "precommit-lost", "reject", "canceled", "revoked",
		"bad-digest", "commit-lost", "commit-rejected", "bad-have", "bad-id",
	} {
		t.Run(mode, func(t *testing.T) {
			c, peer := testControlPeer(t)
			c.delivery = &policyDelivery{}
			c.delivery.published(proto.Policy{Allowed: []string{"task"}})
			r := c.replay
			if mode == "precommit-lost" {
				c.emit = func(event Traffic) {
					if event.Request == "chunk" && event.Response == "ok" {
						peer.Close()
						<-r.peer.sess.Done()
					}
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			peer.SetDeadline(time.Now().Add(12 * time.Second))
			data := make([]byte, station.InlineBytes+1)
			if mode == "bad-id" {
				trace, progress, err := r.PutLocalBlocksProgress(ctx, 0, "素材/测试.txt", data, true)
				if len(trace) != 0 || progress != (UploadProgress{}) || err == nil {
					t.Fatal(trace, progress, err)
				}
				return
			}
			lanes := 1
			if mode == "all-lost" {
				data = make([]byte, station.ChunkSize+2)
				lanes = 2
			}
			type result struct {
				trace    []string
				progress UploadProgress
				err      error
			}
			finished := make(chan result, 1)
			go func() {
				tr, p, e := r.PutLocalBlocksProgress(ctx, 9, "素材/测试.txt", data, mode == "revoked")
				finished <- result{tr, p, e}
			}()
			put := mustRead(t, peer)
			var meta proto.PutReq
			if put.T != "put" || put.Decode(&meta) != nil || meta.Xfer == "" {
				t.Fatal("put")
			}
			grant := proto.PutReply{Xfer: meta.Xfer, Chunk: station.ChunkSize, Conns: lanes}
			if mode == "bad-have" {
				grant.Have = [][2]int{{0, 1}}
			}
			mustSend(t, peer, "reply", put.ID, grant)
			var want UploadProgress
			trace := []string{"put"}
			closed := false

			if mode != "bad-have" {
				trace = append(trace, slices.Repeat([]string{"xfer.pc"}, lanes)...)
				trace = append(trace, slices.Repeat([]string{"chunk"}, lanes)...)
				id, _ := localTestSlice(t, peer, meta.Xfer, "write")
				switch mode {
				case "offline", "all-lost":
					if mode == "all-lost" {
						localTestSlice(t, peer, meta.Xfer, "write")
					}
					peer.Close()
					closed = true
					want.Resumable = true
				case "reject", "bad-digest":
					code := "offline"
					if mode == "bad-digest" {
						code = "checksum"
					}
					// A station error must not impersonate local pipe loss.
					mustSend(t, peer, "error", id, proto.ErrorBody{Code: code, Msg: ErrLocalStreamsBroken.Error()})
				case "canceled":
					cancel()
				case "precommit-lost":
					mustSend(t, peer, "reply", id, struct{}{})
					closed = true
					want = UploadProgress{0, 1, int64(len(data)), true}
				case "revoked":
					c.delivery.published(proto.Policy{})
					mustSend(t, peer, "reply", id, struct{}{})
					want = UploadProgress{0, 1, int64(len(data)), false}
				case "commit-lost", "commit-rejected":
					mustSend(t, peer, "reply", id, struct{}{})
					want = UploadProgress{0, 1, int64(len(data)), false}
					trace = append(trace, "commit")
					id, _ = localTestSlice(t, peer, meta.Xfer, "commit")
					if mode == "commit-lost" {
						peer.Close()
						closed = true
					} else {
						mustSend(t, peer, "error", id, proto.ErrorBody{Code: "checksum", Msg: "校验失败"})
					}
				}
			}
			if !closed {
				id, _ := localTestSlice(t, peer, meta.Xfer, "release")
				mustSend(t, peer, "reply", id, struct{}{})
			}
			select {
			case got := <-finished:
				checkDownloadIdle(t, r)
				if got.err == nil || got.progress != want || !slices.Equal(got.trace, trace) || r.LocalStatus().LastXfer != nil {
					t.Fatal(got)
				}
				if errors.Is(got.err, ErrLocalStreamsBroken) != want.Resumable ||
					errors.Is(got.err, ErrCommitUnconfirmed) != (mode == "commit-lost") ||
					errors.Is(got.err, context.Canceled) != (mode == "canceled") ||
					errors.Is(got.err, ErrUploadInterrupted) {
					t.Fatal("wrong failure", got.err)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("worker not released")
			}
		})
	}
}
