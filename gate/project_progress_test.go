package gate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"slices"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

// Advance an injected clock on actual verification or blob receipt. The
// underlying pipe's write deadline is already expired from the previous
// request, so every delivered frame must also refresh the write budget.
func TestProjectCommitProgress(t *testing.T) {
	const step = vmproto.MaxSyncInline
	const size = 2*step + 7
	for _, kind := range []string{"fast", "slow", "rejected", "invalid", "closed", "write-fail", "after-ack", "vm-stopping", "paused", "revoked", "cancelled", "denied"} {
		t.Run(kind, func(t *testing.T) {
			c, peer := testControlPeer(t)
			g := c.replay.peer
			g.mu.Lock()
			g.sess.Caps = append(g.sess.Caps, "vm-files", "vm-project-sync")
			g.status.VMState = "running"
			previous := proto.XferStat{Kind: "get", Bytes: 123}
			g.lastXfer = &previous
			g.mu.Unlock()
			input := bytes.Repeat([]byte("z"), size)
			digest := fmt.Sprintf("%x", sha256.Sum256(input))
			batch, err := station.NewProjectUpload(t.TempDir(), size, digest)
			if err != nil {
				t.Fatal(err)
			}
			defer batch.Close()
			if kind == "invalid" {
				input[0] = 'x'
			}
			if err = batch.Put(0, input); err != nil {
				t.Fatal(err)
			}
			transfers := &c.replay.transfers
			token, err := transfers.newXfer(uploadRequest{ID: "abcdef0102030405abcdef0102030405", Project: "demo", Size: size, Hash: digest}, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			q := transfers.slots[token]
			q.batch = batch
			if _, code := transfers.attach(token, 0, time.Now()); code != "" {
				t.Fatal(code)
			}
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			_ = b.SetDeadline(time.Now().Add(4 * time.Second))
			_ = a.SetWriteDeadline(time.Unix(1, 0))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if kind == "closed" {
				b.Close()
			}
			if kind == "cancelled" {
				cancel()
			}
			if kind == "denied" {
				g.mu.Lock()
				g.status.Tiers = []string{"task"}
				g.mu.Unlock()
			}
			history := []string{}
			send := func(req proto.Msg, frame string, body any) error {
				history = append(history, frame)
				if kind == "write-fail" || kind == "after-ack" {
					b.Close()
				}
				m, e := proto.NewMsg(frame, req.ID, body)
				if e != nil {
					return e
				}
				e = proto.WriteMsg(a, m)
				_ = a.SetWriteDeadline(time.Unix(1, 0))
				return e
			}
			stamp := time.Unix(1, 0)
			var ticks int
			now := func() time.Time {
				// One initial sample and three reads precede the first ACK.
				ticks++
				switch kind {
				case "fast", "vm-stopping", "paused", "revoked":
				case "after-ack":
					if ticks == 5 {
						stamp = stamp.Add(5 * time.Second)
					}
				default:
					stamp = stamp.Add(5 * time.Second)
				}
				return stamp
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer transfers.endXfer(token, 0)
				c.commitProjectStream(ctx, a, proto.Msg{T: "commit"}, q, send, now)
			}()
			progress := func(want int64) {
				msg := mustRead(t, b)
				var p proto.Progress
				if msg.ID != 0 || msg.T != "progress" || msg.Decode(&p) != nil || p.Done != want {
					t.Fatalf("want progress %d got %+v %d", want, msg, p.Done)
				}
			}
			read := kind == "slow" || kind == "rejected" || kind == "invalid"
			if read {
				for _, v := range []int64{step, 2 * step, size} {
					progress(v)
				}
			}
			n := map[string]int{"fast": 3, "slow": 3, "rejected": 2, "after-ack": 1, "vm-stopping": 1, "paused": 1, "revoked": 1}[kind]
			for i := 0; i < n; i++ {
				m := mustRead(t, peer)
				var payload vmproto.ProjectSyncRequest
				end := min((i+1)*step, size)
				if m.T != "sync.project" || m.ID != uint64(i+1) || m.Decode(&payload) != nil || payload.Op != "blob" || payload.Project != q.Project || payload.ID != q.ID || payload.Hash != digest || payload.Offset != int64(i)*step || payload.Final != (i == 2) || !bytes.Equal(input[i*step:end], payload.Data) {
					t.Fatalf("bad blob %d: %s %d", i, m.T, m.ID)
				}
				if kind == "rejected" && i == 1 {
					mustSend(t, peer, "error", m.ID, proto.ErrorBody{Code: "expired", Msg: "expired"})
				} else {
					g.mu.Lock()
					switch kind {
					case "vm-stopping":
						g.status.VMState = "stopping"
					case "paused":
						g.status.Paused = true
					case "revoked":
						g.status.Tiers = []string{"task"}
					}
					g.mu.Unlock()
					mustSend(t, peer, "reply", m.ID, struct{}{})
					if read && i < 2 {
						progress(size)
					}
				}
			}
			success := kind == "fast" || kind == "slow"
			if kind != "closed" && kind != "cancelled" && kind != "write-fail" && kind != "after-ack" {
				msg := mustRead(t, b)
				if msg.ID != 0 || success && msg.T != "ok" || !success && msg.T != "error" {
					t.Fatalf("terminal %s %s", kind, msg.T)
				}
				if kind == "rejected" {
					var body proto.ErrorBody
					if msg.Decode(&body) != nil || body.Code != "expired" || body.Msg != "expired" {
						t.Fatal("missing remote error")
					}
				}
			}
			select {
			case <-done:
			case <-time.After(4 * time.Second):
				t.Fatal("commit blocked")
			}
			if len(transfers.slots) != 0 {
				t.Fatal("project transfer slot not released")
			}
			if (kind == "write-fail" || kind == "after-ack") && !slices.Equal(history, []string{"progress"}) || (kind == "cancelled" || kind == "closed") && len(history) != 0 {
				t.Fatalf("extra writes %v", history)
			}
			g.mu.Lock()
			defer g.mu.Unlock()
			if !success && (g.lastXfer != &previous || previous != (proto.XferStat{Kind: "get", Bytes: 123})) {
				t.Fatal("failed transfer replaced previous stats")
			}
			if g.nextID != uint64(n) || len(g.pending) != 0 || success && (g.lastXfer == nil || g.lastXfer.Bytes != size || g.lastXfer.Kind != "sync.put") {
				t.Fatalf("forwarded %d pending %d stat %+v", g.nextID, len(g.pending), g.lastXfer)
			}
		})
	}
}
