package gate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

const downloadPath = "成果/合成样本.zip"

func checkDownloadIdle(t *testing.T, r *Replay) {
	t.Helper()
	r.transfers.mu.Lock()
	defer r.transfers.mu.Unlock()
	r.peer.mu.Lock()
	defer r.peer.mu.Unlock()
	if len(r.transfers.slots) != 0 || len(r.peer.pending) != 0 {
		t.Fatal("download leaked a transfer or forwarding slot")
	}
}

func TestLocalFolderDownloadFromVM(t *testing.T) {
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
	f, err := vmagent.OpenFolderService(area)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	c, peer := testControlPeer(t)
	r := c.replay
	r.control = nil // Same setup as a local station with no listening control socket.
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	peer.SetDeadline(time.Now().Add(60 * time.Second))
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer peer.Close()
		for {
			req, err := proto.ReadMsg(peer)
			if err != nil {
				return
			}
			reply, err := f.Handle(ctx, req)
			if err != nil || proto.WriteMsg(peer, reply) != nil {
				return
			}
		}
	}()
	defer func() { peer.Close(); <-done }()
	name := filepath.Join(base, vmagent.DesktopDir, downloadPath)
	for i, n := range []int{station.InlineBytes + 1, station.ChunkSize, station.ChunkSize + 137, LocalAttachmentLimit} {
		// An incompressible block followed by distinct highly compressible
		// blocks exercises both encodings and the final short block.
		src := make([]byte, n)
		_, _ = rand.NewChaCha8([32]byte{42}).Read(src[:min(n, station.ChunkSize)])
		for j := station.ChunkSize; j < len(src); j++ {
			src[j] = byte(j / station.ChunkSize)
		}
		if err = os.WriteFile(name, src, 0600); err != nil {
			t.Fatal(err)
		}
		got, trace, err := r.GetLocalBlocks(ctx, uint64(i+1), downloadPath, int64(n))
		blocks := station.FolderBlocks(int64(n))
		want := append([]string{"get"}, slices.Repeat([]string{"xfer.pc"}, station.Connections(blocks))...)
		want = append(want, slices.Repeat([]string{"want"}, blocks)...)
		if err != nil || !bytes.Equal(got, src) || !slices.Equal(trace, append(want, "sum")) {
			t.Fatal(n, len(got), trace, err)
		}
		x := r.LocalStatus().LastXfer
		if x == nil || x.Kind != "get" || x.Bytes != int64(n) || x.Ms < 1 {
			t.Fatal(x)
		}
		checkDownloadIdle(t, r)
	}
}

func TestLocalFolderDownloadBounds(t *testing.T) {
	r := &Replay{}
	const n = station.InlineBytes + 1
	for _, tc := range []struct {
		path string
		size int64
		id   uint64
	}{
		{downloadPath, station.InlineBytes, 1}, {downloadPath, LocalAttachmentLimit + 1, 1},
		{"", n, 1}, {"../x", n, 1}, {"成果/x/", n, 1}, {downloadPath, n, 0},
	} {
		if data, trace, err := r.GetLocalBlocks(t.Context(), tc.id, tc.path, tc.size); err == nil || data != nil || len(trace) != 0 {
			t.Fatal(tc)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if data, trace, err := r.GetLocalBlocks(ctx, 1, downloadPath, n); !errors.Is(err, context.Canceled) || data != nil || len(trace) != 0 {
		t.Fatal(err, trace)
	}
}

func TestLocalFolderDownloadGrant(t *testing.T) {
	for _, tc := range []string{
		"malformed", "bad-chunk", "bad-size", "bad-lanes", "missing-grant", "wrong-grant",
		"mixed-inline", "bad-codecs", "cancel-meta", "cancel-unanswered", "revoked", "rate-limited",
		"short", "read-error", "cancel-read", "cancel-sum", "bad-sum", "bad-sum-size",
		"revoked-sum", "sum-error", "raw", "compressed",
	} {
		t.Run(tc, func(t *testing.T) {
			c, peer := testControlPeer(t)
			c.delivery = &policyDelivery{}
			c.delivery.published(proto.Policy{Allowed: []string{"task"}})
			r := c.replay
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			const n = station.InlineBytes + 1
			src := bytes.Repeat([]byte("x"), n)
			result := make(chan struct{})
			var data []byte
			var trace []string
			var err error
			go func() {
				defer close(result)
				data, trace, err = r.GetLocalBlocks(ctx, 103, downloadPath, n)
			}()
			m := mustRead(t, peer)
			var q proto.GetReq
			if m.T != "get" || m.Decode(&q) != nil || q.Path != downloadPath || q.Xfer == "" || q.Max != n {
				t.Fatal(m.T, q.Max)
			}
			grant := map[string]any{"xfer": q.Xfer, "conns": 1, "size": n, "chunk": station.ChunkSize}
			switch tc {
			case "malformed":
				grant["chunk"] = "invalid"
			case "bad-chunk":
				grant["chunk"] = station.ChunkSize - 1
			case "bad-size":
				grant["size"] = n + 1
			case "bad-lanes":
				grant["conns"] = station.MaxConnections + 1
			case "missing-grant":
				delete(grant, "xfer")
			case "wrong-grant":
				grant["xfer"] = "wrong"
			case "mixed-inline":
				grant["data"] = ""
			case "bad-codecs":
				grant["z"] = true
			case "cancel-meta", "cancel-unanswered":
				cancel()
			case "rate-limited":
				r.window.mu.Lock()
				r.window.stamps[r.window.next] = time.Now()
				r.window.mu.Unlock()
			case "revoked":
				c.delivery.published(proto.Policy{})
			case "compressed":
				grant["z"] = []string{"zlib"}
			}
			if tc != "cancel-unanswered" {
				mustSend(t, peer, "reply", m.ID, grant)
			}
			switch tc {
			case "malformed", "bad-chunk", "bad-size", "bad-lanes", "missing-grant", "wrong-grant",
				"mixed-inline", "bad-codecs", "cancel-meta", "cancel-unanswered", "revoked", "rate-limited":
			default:
				id, s := localTestSlice(t, peer, q.Xfer, "read")
				if s.Index != 0 || s.Offset != 0 {
					t.Fatal(s.Index, s.Offset)
				}
				switch tc {
				case "cancel-read":
					cancel()
				case "short":
					mustSend(t, peer, "reply", id, station.FileSlice{Data: src[:n-1]})
				case "read-error":
					mustSend(t, peer, "error", id, proto.ErrorBody{Code: "io"})
				default:
					mustSend(t, peer, "reply", id, station.FileSlice{Data: src})
					id, _ = localTestSlice(t, peer, q.Xfer, "sum")
					sum := proto.SumReply{Sha256: fmt.Sprintf("%x", sha256.Sum256(src)), Size: n}
					switch tc {
					case "cancel-sum":
						cancel()
					case "sum-error":
						mustSend(t, peer, "error", id, proto.ErrorBody{Code: "io"})
					default:
						switch tc {
						case "bad-sum":
							sum.Sha256 = fmt.Sprintf("%x", sha256.Sum256(src[1:]))
						case "bad-sum-size":
							sum.Size++
						case "revoked-sum":
							c.delivery.published(proto.Policy{})
						}
						mustSend(t, peer, "reply", id, sum)
					}
				}
			}
			id, _ := localTestSlice(t, peer, q.Xfer, "release")
			mustSend(t, peer, "reply", id, struct{}{})
			select {
			case <-result:
			case <-time.After(3 * time.Second):
				t.Fatal("download did not close")
			}
			checkDownloadIdle(t, r)
			stat := r.LocalStatus().LastXfer
			if tc == "raw" || tc == "compressed" {
				if err != nil || !bytes.Equal(data, src) || stat == nil || !slices.Equal(trace, []string{"get", "xfer.pc", "want", "sum"}) {
					t.Fatal(err, trace, stat)
				}
			} else if data != nil || err == nil || stat != nil || ctx.Err() != nil && !errors.Is(err, context.Canceled) {
				t.Fatal(err, trace, stat)
			}
		})
	}
}

func TestLocalFolderDownloadFrame(t *testing.T) {
	src := bytes.Repeat([]byte("z"), 4096)
	compressed := compressChunk(src)
	digest := fmt.Sprintf("%x", sha256.Sum256(src))
	for _, tc := range []string{"raw", "compressed", "index", "omitted-index", "encoding", "truncated", "hash", "trailing", "too-long", "unnegotiated"} {
		header := map[string]any{"i": 0, "sha256": digest, "z": "zlib", "n": len(compressed)}
		payload := compressed
		length := len(src)
		switch tc {
		case "raw":
			delete(header, "z")
			delete(header, "n")
			payload = src
		case "index":
			header["i"] = 1
		case "omitted-index":
			delete(header, "i")
		case "encoding":
			header["z"] = "unknown"
		case "truncated":
			payload = payload[1:]
		case "hash":
			header["sha256"] = fmt.Sprintf("%x", sha256.Sum256(src[1:]))
		case "trailing":
			payload = append(bytes.Clone(payload), 0)
			header["n"] = len(payload)
		case "too-long":
			length--
		}
		m, err := proto.NewMsg("chunk", 0, header)
		if err != nil {
			t.Fatal(err)
		}
		got, err := localDownloadChunk(bytes.NewReader(payload), m, 0, length, tc != "unnegotiated")
		if tc == "raw" || tc == "compressed" {
			if err != nil || !bytes.Equal(got, src) {
				t.Fatal(tc, err)
			}
		} else if err == nil || got != nil {
			t.Fatal(tc)
		}
	}
}
