package gate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"slices"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

type localPutResult struct {
	trace []string
	err   error
}

func startLocalTestPut(t *testing.T, ctx context.Context, r *Replay, peer net.Conn, data []byte) (string, uint64, <-chan localPutResult) {
	t.Helper()
	out := make(chan localPutResult, 1)
	go func() {
		trace, e := r.PutLocalBlocks(ctx, 18, "素材/合成.txt", data)
		out <- localPutResult{trace, e}
	}()
	m := mustRead(t, peer)
	var q proto.PutReq
	if m.T != "put" || m.Decode(&q) != nil || q.Xfer == "" || q.Size != int64(len(data)) || len(q.Data) != 0 || q.Sha256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatal("bad metadata", m.T, q.Size)
	}
	return q.Xfer, m.ID, out
}

func localTestSlice(t *testing.T, peer net.Conn, token, op string) (uint64, station.FileSlice) {
	t.Helper()
	m := mustRead(t, peer)
	var part station.FileSlice
	if m.T != "fixture.folder" || m.Decode(&part) != nil || part.Op != op || part.Xfer != token {
		t.Fatal("want", op, "got", m.T, part.Op)
	}
	return m.ID, part
}

func finishLocalTestPut(t *testing.T, r *Replay, peer net.Conn, token string, out <-chan localPutResult) localPutResult {
	t.Helper()
	release, _ := localTestSlice(t, peer, token, "release")
	mustSend(t, peer, "reply", release, struct{}{})
	select {
	case result := <-out:
		r.transfers.mu.Lock()
		defer r.transfers.mu.Unlock()
		if len(r.transfers.slots) != 0 {
			t.Fatal("grant still active")
		}
		return result
	case <-time.After(3 * time.Second):
		t.Fatal("lane was not joined")
	}
	return localPutResult{}
}

func TestLocalFolderEarlyExit(t *testing.T) {
	for _, fault := range []string{"malformed", "range", "revoked", "canceled-before-attach", "canceled-during-write", "rejected", "commit-failure"} {
		t.Run(fault, func(t *testing.T) {
			c, peer := testControlPeer(t)
			c.delivery = &policyDelivery{}
			c.delivery.published(proto.Policy{Allowed: []string{"task"}})
			r := c.replay
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			data := bytes.Repeat([]byte{7}, station.InlineBytes+1)
			token, id, out := startLocalTestPut(t, ctx, r, peer, data)
			meta := map[string]any{"xfer": token, "chunk": station.ChunkSize, "conns": 1}
			switch fault {
			case "malformed":
				meta["have"] = "bad"
			case "range":
				meta["have"] = [][2]int{{1, 2}}
			case "revoked":
				c.delivery.published(proto.Policy{})
			case "canceled-before-attach":
				cancel()
			}
			mustSend(t, peer, "reply", id, meta)
			switch fault {
			case "canceled-during-write", "rejected", "commit-failure":
				wid, w := localTestSlice(t, peer, token, "write")
				if !bytes.Equal(w.Data, data) || w.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
					t.Fatal("payload")
				}
				if fault == "canceled-during-write" {
					cancel()
				} else {
					if fault == "commit-failure" {
						mustSend(t, peer, "reply", wid, struct{}{})
						wid, _ = localTestSlice(t, peer, token, "commit")
					}
					mustSend(t, peer, "error", wid, proto.ErrorBody{Code: "checksum", Msg: "校验失败"})
				}
			}
			result := finishLocalTestPut(t, r, peer, token, out)
			if result.err == nil || r.LocalStatus().LastXfer != nil {
				t.Fatal(result, "failure recorded as success")
			}
			if ctx.Err() != nil && !errors.Is(result.err, context.Canceled) {
				t.Fatal(result.err)
			}
			if slices.Contains(result.trace, "commit") != (fault == "commit-failure") {
				t.Fatal(result.trace)
			}
		})
	}
}

func TestLocalFolderResumeRanges(t *testing.T) {
	for _, last := range []int{0, 1} {
		c, peer := testControlPeer(t)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		data := make([]byte, station.ChunkSize+1)
		data[len(data)-1] = 42
		token, id, out := startLocalTestPut(t, ctx, c.replay, peer, data)
		mustSend(t, peer, "reply", id, proto.PutReply{Xfer: token, Chunk: station.ChunkSize, Conns: 1, Have: [][2]int{{0, last}}})
		want := []string{"put", "xfer.pc"}
		if last == 0 {
			wid, w := localTestSlice(t, peer, token, "write")
			if w.Index != 1 || w.Offset != 0 || !bytes.Equal(w.Data, []byte{42}) {
				t.Fatal("wrong resumed block")
			}
			mustSend(t, peer, "reply", wid, struct{}{})
			want = append(want, "chunk")
		}
		commit, _ := localTestSlice(t, peer, token, "commit")
		mustSend(t, peer, "reply", commit, struct{}{})
		result := finishLocalTestPut(t, c.replay, peer, token, out)
		cancel()
		if result.err != nil || !slices.Equal(result.trace, append(want, "commit")) {
			t.Fatal(result)
		}
	}
}

func TestLocalFolderInvalidMetadata(t *testing.T) {
	var r Replay
	big := make([]byte, LocalAttachmentLimit+1)
	for _, q := range []struct {
		path string
		n    int
	}{{"素材/x", station.InlineBytes}, {"素材/x", len(big)}, {"../bad", station.InlineBytes + 1}} {
		if tr, e := r.PutLocalBlocks(t.Context(), 1, q.path, big[:q.n]); e == nil || len(tr) != 0 {
			t.Fatal(tr, e)
		}
	}
}
