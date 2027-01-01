package gate

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

// Use actual pipe deadlines. Once the second pipe has seen the forwarded
// request, advancing this endpoint to its expired deadline models the PC
// connection after a long station operation without a five-minute sleep.
type pcDeadlinePipe struct {
	net.Conn
	idle  chan time.Duration
	write chan time.Duration
}

func (p *pcDeadlinePipe) SetDeadline(at time.Time) error {
	err := p.Conn.SetDeadline(at)
	p.idle <- time.Until(at)
	return err
}

func (p *pcDeadlinePipe) SetWriteDeadline(at time.Time) error {
	err := p.Conn.SetWriteDeadline(at)
	p.write <- time.Until(at)
	return err
}

func requirePCBudget(t *testing.T, events <-chan time.Duration, want time.Duration) {
	t.Helper()
	select {
	case d := <-events:
		if d <= want-time.Second || d > want {
			t.Fatalf("deadline budget %v, want %v", d, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("no deadline for %v", want)
	}
}

func pcDeadlineControl(t *testing.T) (*control, net.Conn, net.Conn, *pcDeadlinePipe, <-chan struct{}) {
	t.Helper()
	c, peer := testControlPeer(t)
	g := c.replay.peer
	g.mu.Lock()
	g.sess.Caps = append(g.sess.Caps, "vm-files", "vm-project-sync")
	g.status.VMState = "running"
	g.mu.Unlock()
	a, pc := net.Pipe()
	_ = pc.SetDeadline(time.Now().Add(5 * time.Second))
	p := &pcDeadlinePipe{Conn: a, idle: make(chan time.Duration, 8), write: make(chan time.Duration, 8)}
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	go func() { defer close(done); c.servePc(ctx, p) }()
	t.Cleanup(func() {
		cancel()
		_ = pc.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("control worker did not exit")
		}
	})
	requirePCBudget(t, p.idle, 5*time.Minute)
	return c, peer, pc, p, done
}

const controlTransferID = "0123456789abcdef0123456789abcdef"

func sendLongPCRequest(t *testing.T, peer, pc net.Conn, pipe *pcDeadlinePipe, kind string, value any) uint64 {
	t.Helper()
	request, err := proto.NewMsg(kind, 417, value)
	if err != nil {
		t.Fatal(err)
	}
	if err = proto.WriteMsg(pc, request); err != nil {
		t.Fatal(err)
	}
	forwarded := mustRead(t, peer)
	if forwarded.ID == 0 || forwarded.ID == request.ID || forwarded.T != kind || !bytes.Equal(forwarded.Body, request.Body) {
		t.Fatalf("unexpected forwarded request: %+v", forwarded)
	}
	// Set the underlying deadline directly, bypassing the observer.
	if err = pipe.Conn.SetDeadline(time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	return forwarded.ID
}

func TestPCLongControlReply(t *testing.T) {
	const guest = "/home/dev/task.txt"
	for _, tc := range []struct {
		name, kind     string
		request, reply any
	}{
		{"get", "vm.files.get", station.VMFileRequest{ID: controlTransferID, Guest: guest}, station.VMFileResult{Path: "成果/task.txt", Bytes: 17}},
		{"put", "vm.files.put", station.VMFileRequest{ID: controlTransferID, Path: "素材/task.txt", Guest: guest}, station.VMFileResult{Path: guest, Bytes: 17}},
		{"plan", "sync.project", vmproto.ProjectSyncRequest{Op: "plan", Project: "demo", ID: controlTransferID}, vmproto.ProjectSyncResult{Done: true}},
		{"commit", "sync.project", vmproto.ProjectSyncRequest{Op: "commit", Project: "demo", ID: controlTransferID}, vmproto.ProjectSyncResult{Done: true}},
	} {
		for _, result := range []string{"reply", "error"} {
			t.Run(tc.name+"/"+result, func(t *testing.T) {
				_, peer, pc, pipe, _ := pcDeadlineControl(t)
				id := sendLongPCRequest(t, peer, pc, pipe, tc.kind, tc.request)
				body := tc.reply
				if result == "error" {
					body = proto.ErrorBody{Code: "conflict", Msg: "目标已变化"}
				}
				want, err := proto.NewMsg(result, id, body)
				if err != nil {
					t.Fatal(err)
				}
				if err := proto.WriteMsg(peer, want); err != nil {
					t.Fatal(err)
				}
				got := mustRead(t, pc)
				if got.T != want.T || got.ID != 417 || !bytes.Equal(got.Body, want.Body) {
					t.Fatalf("mismatched slow reply: %+v", got)
				}
				requirePCBudget(t, pipe.write, 5*time.Second)
				requirePCBudget(t, pipe.idle, 5*time.Minute)
				mustSend(t, pc, "status", 418, struct{}{})
				var st proto.PcStatus
				if next := mustRead(t, pc); next.ID != 418 || next.T != "reply" || next.Decode(&st) != nil || !st.Online {
					t.Fatalf("lost next request: %+v", next)
				}
				if probe := mustRead(t, peer); probe.T != "ping" {
					t.Fatalf("unexpected repeated request: %s", probe.T)
				}
				mustSend(t, peer, "pong", 0, nil)
			})
		}
	}
}

func TestPCLongControlDisconnect(t *testing.T) {
	for _, side := range []string{"pc", "station"} {
		t.Run(side, func(t *testing.T) {
			c, peer, pc, pipe, done := pcDeadlineControl(t)
			id := sendLongPCRequest(t, peer, pc, pipe, "sync.project", vmproto.ProjectSyncRequest{Op: "commit", Project: "demo", ID: controlTransferID})
			if side == "pc" {
				_ = pc.Close()
				mustSend(t, peer, "reply", id, vmproto.ProjectSyncResult{Done: true})
			} else {
				_ = peer.Close()
				var fault proto.ErrorBody
				if got := mustRead(t, pc); got.ID != 417 || got.T != "error" || got.Decode(&fault) != nil || fault.Code != "offline" {
					t.Fatalf("lost station disconnect: %+v", got)
				}
				mustSend(t, pc, "status", 418, struct{}{})
				var st proto.PcStatus
				if got := mustRead(t, pc); got.ID != 418 || got.T != "reply" || got.Decode(&st) != nil || st.Online {
					t.Fatalf("stale status after disconnect: %+v", got)
				}
				_ = pc.Close()
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("worker blocked after disconnect")
			}
			g := c.replay.peer
			g.mu.Lock()
			defer g.mu.Unlock()
			if len(g.pending) != 0 || g.nextID != 1 {
				t.Fatalf("pending=%d forwarded=%d", len(g.pending), g.nextID)
			}
		})
	}
}

func TestPCControlIdleDeadline(t *testing.T) {
	_, _, pc, pipe, done := pcDeadlineControl(t)
	if err := pipe.Conn.SetReadDeadline(time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("idle control connection did not expire")
	}
	if _, err := proto.ReadMsg(pc); err == nil {
		t.Fatal("unexpected response on idle connection")
	}
}
