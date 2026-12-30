package gate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

type localResumeResult struct {
	data  []byte
	trace []string
	err   error
}

// Each attempt uses a new station connection and a fresh gate-issued grant.
// The only state carried across attempts belongs to the receiving PC.
func startResumeDownload(t *testing.T, ctx context.Context, c *control, peer net.Conn, state *LocalDownloadState, size int64, mod time.Time, lanes int) (string, <-chan localResumeResult) {
	t.Helper()
	out := make(chan localResumeResult, 1)
	peer.SetDeadline(time.Now().Add(15 * time.Second))
	go func() {
		data, trace, err := c.replay.GetLocalBlocksResume(ctx, 41, downloadPath, size, state)
		out <- localResumeResult{data, trace, err}
	}()
	m := mustRead(t, peer)
	var req proto.GetReq
	if m.T != "get" || m.Decode(&req) != nil || req.Path != downloadPath || req.Max != size || req.Xfer == "" {
		t.Fatal("missing download grant request", m.T, req.Max)
	}
	mustSend(t, peer, "reply", m.ID, proto.GetReply{
		Xfer: req.Xfer, Size: size, MTime: mod, Conns: lanes, Chunk: station.ChunkSize, Z: []string{"zlib"},
	})
	return req.Xfer, out
}

func finishResumeDownload(t *testing.T, c *control, peer net.Conn, token string, out <-chan localResumeResult) localResumeResult {
	t.Helper()
	if peer != nil {
		id, _ := localTestSlice(t, peer, token, "release")
		mustSend(t, peer, "reply", id, struct{}{})
	}
	select {
	case result := <-out:
		checkDownloadIdle(t, c.replay)
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("resume did not close its lanes")
	}
	return localResumeResult{}
}

func sendResumeBlock(t *testing.T, peer net.Conn, token string, i int, data []byte) {
	t.Helper()
	for off := 0; off < len(data); off += station.FileFrame {
		id, req := localTestSlice(t, peer, token, "read")
		if req.Index != i || req.Offset != int64(off) {
			t.Fatalf("wanted %d@%d, got %d@%d", i, off, req.Index, req.Offset)
		}
		mustSend(t, peer, "reply", id, station.FileSlice{Data: data[off:min(off+station.FileFrame, len(data))]})
	}
}

func sendResumeSum(t *testing.T, peer net.Conn, token string, data []byte) {
	t.Helper()
	id, _ := localTestSlice(t, peer, token, "sum")
	mustSend(t, peer, "reply", id, proto.SumReply{Size: int64(len(data)), Sha256: fmt.Sprintf("%x", sha256.Sum256(data))})
}

func TestLocalFolderDownloadResumeAfterDisconnect(t *testing.T) {
	// First lose a pipe after block 0 was checked, then lose a second one
	// when all blocks are present but the final sum is still outstanding.
	dir := t.TempDir()
	const name = "结果.zip"
	const size = station.ChunkSize + 137
	src := bytes.Repeat([]byte("a"), size)
	copy(src[station.ChunkSize:], "distinct tail")
	mod := time.Unix(1735689600, 924).UTC()
	open := func() *LocalDownloadState {
		s, err := OpenLocalDownload(dir, name)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	state := open()
	c, p := testControlPeer(t)
	token, done := startResumeDownload(t, t.Context(), c, p, state, size, mod, 1)
	sendResumeBlock(t, p, token, 0, src[:station.ChunkSize])
	_, tail := localTestSlice(t, p, token, "read")
	if tail.Index != 1 || tail.Offset != 0 {
		t.Fatal("expected remainder", tail.Index, tail.Offset)
	}
	p.Close()
	got := finishResumeDownload(t, c, nil, token, done)
	if !IsLocalDisconnect(got.err) || got.data != nil || !slices.Equal(got.trace, []string{"get", "xfer.pc", "want", "want"}) {
		t.Fatal(got.err, len(got.data), got.trace)
	}
	if n, sz := state.Progress(); n != 1 || sz != station.ChunkSize {
		t.Fatal(n, sz)
	}

	// Re-opening the partial file simulates a new PC process. Even when
	// just one block is missing, get opens every negotiated lane.
	state = open()
	c, p = testControlPeer(t)
	token, done = startResumeDownload(t, t.Context(), c, p, state, size, mod, 2)
	sendResumeBlock(t, p, token, 1, src[station.ChunkSize:])
	localTestSlice(t, p, token, "sum")
	p.Close()
	got = finishResumeDownload(t, c, nil, token, done)
	if !IsLocalDisconnect(got.err) || got.data != nil || !slices.Equal(got.trace, []string{"get", "xfer.pc", "xfer.pc", "want", "sum"}) {
		t.Fatal(got.err, len(got.data), got.trace)
	}
	if n, sz := state.Progress(); n != 2 || sz != size {
		t.Fatal(n, sz)
	}
	if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
		t.Fatal("published before sum", err)
	}
	c, p = testControlPeer(t)
	token, done = startResumeDownload(t, t.Context(), c, p, state, size, mod, 2)
	sendResumeSum(t, p, token, src)
	got = finishResumeDownload(t, c, p, token, done)
	if got.err != nil || !bytes.Equal(got.data, src) || !slices.Equal(got.trace, []string{"get", "xfer.pc", "xfer.pc", "sum"}) {
		t.Fatal(got.err, len(got.data), got.trace)
	}
	if n, sz := state.Progress(); n != 0 || sz != 0 {
		t.Fatal(n, sz)
	}
	if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(data, src) {
		t.Fatal("bad published data", err, len(data))
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatal("staging files left", err, len(files))
	}
}

func TestLocalFolderDownloadConcurrentRequests(t *testing.T) {
	const size = 2*station.ChunkSize + 39
	for _, scenario := range []string{"cancel", "revoked", "failed", "disconnect"} {
		t.Run(scenario, func(t *testing.T) {
			c, p := testControlPeer(t)
			c.delivery = &policyDelivery{}
			c.delivery.published(proto.Policy{Allowed: []string{"task"}})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var state LocalDownloadState
			token, done := startResumeDownload(t, ctx, c, p, &state, size, time.Unix(42, 0), 3)
			// No read is answered until every lane has issued one. A
			// sequential implementation cannot pass this barrier.
			var ids [3]uint64
			for range ids {
				id, req := localTestSlice(t, p, token, "read")
				if req.Offset != 0 || req.Index < 0 || req.Index >= len(ids) || ids[req.Index] != 0 || id == 0 {
					t.Fatal("unexpected concurrent read", id, req.Index, req.Offset)
				}
				ids[req.Index] = id
			}
			switch scenario {
			case "cancel":
				cancel()
			case "revoked":
				c.delivery.published(proto.Policy{})
				mustSend(t, p, "reply", ids[2], station.FileSlice{Data: make([]byte, 39)})
			case "failed":
				// An error frame with arbitrary station text must not
				// be misclassified as actual loss of a connection.
				mustSend(t, p, "error", ids[2], proto.ErrorBody{Code: "offline", Msg: "EOF"})
			case "disconnect":
				p.Close()
				p = nil
			}
			got := finishResumeDownload(t, c, p, token, done)
			if got.err == nil || got.data != nil || IsLocalDisconnect(got.err) != (scenario == "disconnect") ||
				errors.Is(got.err, context.Canceled) != (scenario == "cancel") ||
				!slices.Equal(got.trace, []string{"get", "xfer.pc", "xfer.pc", "xfer.pc", "want", "want", "want"}) {
				t.Fatal(got.err, len(got.data), got.trace)
			}
			if n, sz := state.Progress(); n != 0 || sz != 0 {
				t.Fatal(n, sz)
			}
			c.replay.peer.mu.Lock()
			defer c.replay.peer.mu.Unlock()
			if c.replay.peer.lastXfer != nil {
				t.Fatal("incomplete transfer counted as successful")
			}
		})
	}
}

func TestLocalFolderDownloadResumeIdentity(t *testing.T) {
	const n = station.InlineBytes + 1
	mod := time.Unix(1111, 2222).UTC()
	src := bytes.Repeat([]byte("x"), n)
	for _, scenario := range []string{"same", "mtime", "unknown-time", "path", "size", "tampered", "revoked-sum"} {
		t.Run(scenario, func(t *testing.T) {
			var s LocalDownloadState
			stamp := mod
			path := downloadPath
			size := int64(n)
			previous := src
			switch scenario {
			case "mtime":
				stamp = stamp.Add(-time.Nanosecond)
			case "unknown-time":
				stamp = time.Time{}
			case "path":
				path = "成果/不同.zip"
			case "size":
				size++
				previous = append(bytes.Clone(src), 0)
			case "tampered":
				previous = bytes.Repeat([]byte("y"), n)
			}
			if err := s.prepareLocked(path, size, stamp); err != nil {
				t.Fatal(err)
			}
			if err := s.storeBlock(0, previous); err != nil {
				t.Fatal(err)
			}
			c, p := testControlPeer(t)
			c.delivery = &policyDelivery{}
			c.delivery.published(proto.Policy{Allowed: []string{"task"}})
			if scenario == "unknown-time" {
				stamp = time.Time{}
			} else {
				stamp = mod
			}
			token, done := startResumeDownload(t, t.Context(), c, p, &s, n, stamp, 1)
			want := []string{"get", "xfer.pc"}
			if scenario != "same" && scenario != "tampered" && scenario != "revoked-sum" {
				sendResumeBlock(t, p, token, 0, src)
				want = append(want, "want")
			}
			id, _ := localTestSlice(t, p, token, "sum")
			if scenario == "revoked-sum" {
				c.delivery.published(proto.Policy{})
			}
			mustSend(t, p, "reply", id, proto.SumReply{Sha256: fmt.Sprintf("%x", sha256.Sum256(src)), Size: n})
			got := finishResumeDownload(t, c, p, token, done)
			if !slices.Equal(got.trace, append(want, "sum")) {
				t.Fatal(got.trace)
			}
			if scenario == "tampered" || scenario == "revoked-sum" {
				if got.data != nil || got.err == nil || IsLocalDisconnect(got.err) || c.replay.LocalStatus().LastXfer != nil {
					t.Fatal("unverified output", len(got.data), got.err)
				}
			} else if got.err != nil || !bytes.Equal(got.data, src) {
				t.Fatal(got.err, len(got.data))
			}
			if n, sz := s.Progress(); scenario != "revoked-sum" && (n != 0 || sz != 0) {
				t.Fatal(n, sz)
			}
		})
	}
}

func TestLocalFolderDownloadReceiverRevocation(t *testing.T) {
	const n = station.InlineBytes + 1
	src := bytes.Repeat([]byte("x"), n)
	for _, phase := range []string{"read", "sum", "allowed", "no-control"} {
		t.Run(phase, func(t *testing.T) {
			c, peer := testControlPeer(t)
			c.delivery = &policyDelivery{}
			c.delivery.published(proto.Policy{Allowed: []string{"task"}})
			if phase == "no-control" {
				c.replay.control = nil
			}
			dir := t.TempDir()
			const name = "结果.bin"
			final := filepath.Join(dir, name)
			prior := []byte("previously published file")
			if err := os.WriteFile(final, prior, 0600); err != nil {
				t.Fatal(err)
			}
			state, err := OpenLocalDownload(dir, name)
			if err != nil {
				t.Fatal(err)
			}
			// Use the same receiver and on-disk checkpoint path as the separate
			// PC process. Only its multiplexed transport is replaced by a pipe.
			worker := func(ctx context.Context, info DownloadGrant, serve func(net.Conn)) ([]byte, []string, error) {
				open := func(lane context.Context) (net.Conn, func()) {
					client, server := net.Pipe()
					joined := make(chan struct{})
					go func() { defer close(joined); serve(server) }()
					stop := context.AfterFunc(lane, func() { client.Close() })
					return client, func() { stop(); client.Close(); <-joined }
				}
				trace, _, err := ReceivePCDownload(ctx, info, state, open, false)
				if err != nil {
					return nil, trace, err
				}
				data, err := os.ReadFile(final)
				return data, trace, err
			}
			result := make(chan localResumeResult, 1)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			go func() {
				data, trace, err := c.replay.GetLocalBlocksVia(ctx, 81, downloadPath, n, worker)
				result <- localResumeResult{data, trace, err}
			}()
			m := mustRead(t, peer)
			var req proto.GetReq
			if m.T != "get" || m.Decode(&req) != nil || req.Xfer == "" {
				t.Fatal("missing receiver grant")
			}
			mustSend(t, peer, "reply", m.ID, proto.GetReply{Xfer: req.Xfer, Size: n, MTime: time.Unix(42, 0), Chunk: station.ChunkSize, Conns: 1, Z: []string{"zlib"}})
			id, _ := localTestSlice(t, peer, req.Xfer, "read")
			// Keep the live status unchanged. Only the policy actually
			// delivered to this connection has been restricted.
			if phase == "read" {
				c.delivery.restrict(proto.Policy{})
			}
			mustSend(t, peer, "reply", id, station.FileSlice{Data: src})
			ops := []string{"get", "xfer.pc", "want"}
			if phase != "read" {
				id, _ = localTestSlice(t, peer, req.Xfer, "sum")
				if phase == "sum" {
					c.delivery.restrict(proto.Policy{})
				}
				mustSend(t, peer, "reply", id, proto.SumReply{Size: n, Sha256: fmt.Sprintf("%x", sha256.Sum256(src))})
				ops = append(ops, "sum")
			}
			got := finishResumeDownload(t, c, peer, req.Xfer, result)
			disk, err := os.ReadFile(final)
			if err != nil {
				t.Fatal(err)
			}
			if phase == "allowed" || phase == "no-control" {
				if got.err != nil || !bytes.Equal(got.data, src) || !bytes.Equal(disk, src) || c.replay.LocalStatus().LastXfer == nil {
					t.Fatal("authorized download failed", got.err, got.trace)
				}
			} else {
				if got.err == nil || IsLocalDisconnect(got.err) || got.data != nil || !bytes.Equal(disk, prior) || c.replay.LocalStatus().LastXfer != nil {
					t.Fatal("revoked transfer was published", got.err, got.trace)
				}
				if phase == "read" {
					if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
						t.Fatal("receiver staged a revoked block", len(files), err)
					}
				}
			}
			if !slices.Equal(got.trace, ops) {
				t.Fatal(got.trace)
			}
		})
	}
}

func TestLocalFolderDownloadDisconnectClassification(t *testing.T) {
	for _, err := range []error{io.EOF, io.ErrUnexpectedEOF, io.ErrClosedPipe, net.ErrClosed, ErrLocalStreamsBroken} {
		if !IsLocalDisconnect(fmt.Errorf("wrapped: %w", err)) {
			t.Fatal(err)
		}
	}
	for _, err := range []error{nil, context.Canceled, context.DeadlineExceeded, errors.Join(io.ErrClosedPipe, context.Canceled), errors.New("EOF"), errDownloadStore} {
		if IsLocalDisconnect(err) {
			t.Fatal(err)
		}
	}
}

func TestDownloadBusyOnGrantOrReceiverLane(t *testing.T) {
	r := new(Replay)
	for range len(r.window.stamps) {
		r.window.take(time.Now().Add(time.Minute))
	}
	ctx := t.Context()
	if _, _, e := r.GetLocalBlocks(ctx, 41, downloadPath, station.InlineBytes+1); !errors.Is(e, ErrLocalBusy) {
		t.Fatal(e)
	}
	grant := DownloadGrant{Token: "test", Lanes: 1}
	worker := func(ctx context.Context, g DownloadGrant, serve func(net.Conn)) ([]byte, []string, error) {
		a, b := net.Pipe()
		defer a.Close()
		go serve(b)
		mustSend(t, a, "xfer.pc", 0, proto.XferAttach{Xfer: g.Token})
		msg := mustRead(t, a)
		if !errors.Is(localFolderError(msg), ErrLocalBusy) {
			t.Fatal(msg)
		}
		return nil, []string{"xfer.pc"}, io.EOF
	}
	_, _, err := r.receiveFromWorker(ctx, grant, worker)
	if !errors.Is(err, ErrLocalBusy) || IsLocalDisconnect(err) {
		t.Fatal(err)
	}
	spoof, _ := proto.NewMsg("error", 0, proto.ErrorBody{Code: "invalid", Msg: ErrLocalBusy.Error()})
	if errors.Is(localFolderError(spoof), ErrLocalBusy) {
		t.Fatal("classified by error text")
	}
}
