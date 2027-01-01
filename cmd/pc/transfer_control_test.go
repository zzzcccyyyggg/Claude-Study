package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

// Give each synthetic control socket its own request sequence. Closing a
// peer immediately after the grant simulates the five-minute idle timeout.
// A nil reply instead drops the connection after reading the operation.
func transferControlPeer(t *testing.T, replies ...any) (net.Conn, <-chan proto.Msg) {
	t.Helper()
	left, right := net.Pipe()
	t.Cleanup(func() { left.Close(); right.Close() })
	seen := make(chan proto.Msg, len(replies))
	go func() {
		defer close(seen)
		defer right.Close()
		_ = right.SetDeadline(time.Now().Add(5 * time.Second))
		for i, body := range replies {
			req, err := proto.ReadMsg(right)
			if err != nil || req.ID != uint64(i+1) {
				t.Errorf("control #%d: %v, %v", i+1, req.T, err)
				return
			}
			seen <- req
			if body == nil {
				return
			}
			reply, err := proto.NewMsg("reply", req.ID, body)
			if err != nil || proto.WriteMsg(right, reply) != nil {
				t.Errorf("control reply #%d failed", i+1)
				return
			}
		}
	}()
	return left, seen
}

func controlTestClient(t *testing.T, conn net.Conn, dial transferControlDial) (*client, *time.Time) {
	t.Helper()
	pinned := filepath.Join(t.TempDir(), "station-2.sock")
	t.Setenv("PC_SOCKET", filepath.Join(t.TempDir(), "other.sock"))
	now := time.Unix(1000, 0)
	p := newTransferControl(conn, pinned, dial, func() time.Time { return now })
	c := &client{route: pinned, conn: p}
	t.Cleanup(c.close)
	return c, &now
}

func TestTransferControlNextFile(t *testing.T) {
	for _, kind := range []string{"put", "get"} {
		t.Run(kind, func(t *testing.T) {
			data := bytes.Repeat([]byte("A"), station.InlineBytes+1)
			second := []byte("second")
			const chunk = station.ChunkSize
			size := int64(len(data))
			var first, last any
			if kind == "put" {
				first = proto.PutReply{Xfer: "test", Chunk: chunk, Conns: 1}
				last = proto.PutReply{Done: true}
			} else {
				first = proto.GetReply{Size: size, MTime: time.Unix(1, 0), Sha256: digestBytes(data), Xfer: "test", Chunk: chunk, Conns: 1}
				last = proto.GetReply{Size: int64(len(second)), Data: second, Sha256: digestBytes(second)}
			}
			old, requests := transferControlPeer(t, first)
			newConn, follow := transferControlPeer(t, last, struct{}{})
			var dialed []string
			c, now := controlTestClient(t, old, func(ctx context.Context, path string, timeout time.Duration) (*client, error) {
				dialed = append(dialed, path)
				return &client{conn: newConn, route: path}, nil
			})
			root := t.TempDir()
			if kind == "put" {
				g := syncLaneFixture{t: t, data: data, grant: syncPutReply{Xfer: "test", Chunk: chunk, Conns: 1}}
				g.beforeOpen = func() error { *now = now.Add(6 * time.Minute); return nil }
				c.openLane = g.open
				_, err := putSharedFile(c, syncTestFile(t, root, "one", data), "one", false)
				g.wg.Wait()
				if err != nil || g.commits != 1 || len(g.chunks) != 1 || len(dialed) != 0 {
					t.Fatal("first put", err, g.commits, g.chunks, dialed)
				}
				if _, err := putSharedFile(c, syncTestFile(t, root, "two", second), "two", false); err != nil {
					t.Fatal(err)
				}
			} else {
				lanes, peers := streamPeers(t, 1)
				c.openLane = func(token string, n int) (net.Conn, error) {
					*now = now.Add(6 * time.Minute)
					return lanes.openLane(token, n)
				}
				go func() {
					peer := peers[0]
					defer peer.Close()
					_ = peer.SetDeadline(time.Now().Add(5 * time.Second))
					want, err := proto.ReadMsg(peer)
					if err != nil || want.T != "want" || want.ID != 0 ||
						transferFrame(peer, "chunk", proto.ChunkHdr{I: 0, Sha256: digestBytes(data)}) != nil || writeAll(peer, data) != nil {
						t.Error("missing want")
						return
					}
					sum, err := proto.ReadMsg(peer)
					if err != nil || sum.T != "sum" || sum.ID != 0 ||
						transferFrame(peer, "progress", proto.Progress{Done: size}) != nil ||
						transferFrame(peer, "ok", proto.SumReply{Size: size, Sha256: digestBytes(data)}) != nil {
						t.Error("missing sum")
					}
				}()
				if _, err := getSharedFile(c, "one", filepath.Join(root, "one"), false, newGetBudget(true)); err != nil || len(dialed) != 0 {
					t.Fatal("first get", err, dialed)
				}
				requireLocalBytes(t, filepath.Join(root, "one"), string(data))
				if _, err := getSharedFile(c, "two", filepath.Join(root, "two"), false, newGetBudget(true)); err != nil {
					t.Fatal(err)
				}
				requireLocalBytes(t, filepath.Join(root, "two"), string(second))
			}
			if err := c.call("status", nil, nil); err != nil || c.next != 2 || len(dialed) != 1 || dialed[0] != c.route {
				t.Fatal("lost pinned route or request sequence", err, c.next, dialed)
			}
			for _, event := range []struct {
				msg  proto.Msg
				path string
			}{{<-requests, "one"}, {<-follow, "two"}} {
				var item struct {
					Path string `json:"path"`
				}
				if event.msg.T != kind || event.msg.Decode(&item) != nil || item.Path != event.path {
					t.Fatal("replayed or skipped file", event.path)
				}
			}
			if (<-follow).T != "status" {
				t.Fatal("unexpected third request")
			}
		})
	}
}

func TestTransferControlProjectCommit(t *testing.T) {
	for _, lost := range []bool{false, true} {
		name := "received"
		if lost {
			name = "lost reply"
		}
		t.Run(name, func(t *testing.T) {
			body := bytes.Repeat([]byte("x"), vmproto.MaxSyncInline+1)
			file := syncTestFile(t, t.TempDir(), "blob", body)
			info, err := os.Stat(file)
			if err != nil {
				t.Fatal(err)
			}
			blob, _, err := scanSyncFile(file, info, false)
			if err != nil {
				t.Fatal(err)
			}
			base := vmproto.ProjectSyncRequest{Project: "demo", ID: strings.Repeat("a", 32)}
			grant := syncPutReply{Xfer: "test", Chunk: station.ChunkSize, Conns: 1}
			old, registration := transferControlPeer(t, grant)
			var reply any = vmproto.ProjectSyncResult{Done: true}
			if lost {
				reply = nil
			}
			replacement, commit := transferControlPeer(t, reply)
			dials := 0
			c, now := controlTestClient(t, old, func(ctx context.Context, path string, timeout time.Duration) (*client, error) {
				dials++
				cutoff, ok := ctx.Deadline()
				if !ok || time.Until(cutoff) < 30*time.Minute || timeout != 10*time.Second {
					t.Error("missing project deadline", cutoff, timeout)
				}
				return &client{conn: replacement, route: path}, nil
			})
			g := syncLaneFixture{t: t, data: body, grant: grant, beforeOpen: func() error { *now = now.Add(6 * time.Minute); return nil }}
			c.openLane = g.open
			err = blob.sendLarge(c, func() (syncPutReply, error) {
				var result syncPutReply
				q := map[string]any{"project": base.Project, "id": base.ID, "sha256": blob.hash, "size": blob.size}
				err := syncRequest(c, "sync.put", q, &result, 45*time.Second, time.Sleep)
				return result, err
			})
			g.wg.Wait()
			if err != nil || g.commits != 1 || dials != 0 || (<-registration).T != "sync.put" {
				t.Fatal("grant", err, g.commits, dials)
			}
			var result vmproto.ProjectSyncResult
			err = syncCallProject(c, base)(vmproto.ProjectSyncRequest{Op: "commit"}, &result)
			if (err != nil) != lost || result.Done == lost || dials != 1 || c.next != 1 {
				t.Fatal("project commit outcome", err, result.Done, c.next, dials)
			}
			req := <-commit
			var q vmproto.ProjectSyncRequest
			if req.T != "sync.project" || req.Decode(&q) != nil || q.Op != "commit" || q.ID != base.ID || q.Project != base.Project {
				t.Fatalf("project changed across controls: %s", req.Body)
			}
		})
	}
}

func TestTransferControlNeedsConfirmedData(t *testing.T) {
	for _, tc := range []struct {
		name    string
		elapsed time.Duration
		skip    bool
		finish  error
	}{
		{"short", time.Minute, false, nil},
		{"no data", 6 * time.Minute, true, nil},
		{"no final reply", 6 * time.Minute, false, io.ErrUnexpectedEOF},
		{"negative final reply", 6 * time.Minute, false, &remoteError{Code: "denied"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, requests := transferControlPeer(t, struct{}{}, struct{}{}, struct{}{})
			c, now := controlTestClient(t, old, func(context.Context, string, time.Duration) (*client, error) {
				t.Fatal("unexpected renewal")
				return nil, io.EOF
			})
			if err := c.call("put", nil, nil); err != nil {
				t.Fatal(err)
			}
			*now = now.Add(tc.elapsed)
			if !tc.skip {
				lanes, _ := streamPeers(t, 1)
				c.openLane = lanes.openLane
				err := c.fileStreams("test", 1, nil, nil, func(net.Conn) error { return tc.finish })
				if !errors.Is(err, tc.finish) {
					t.Fatal(err)
				}
			}
			if err := c.call("status", nil, nil); err != nil {
				t.Fatal(err)
			}
			*now = now.Add(6 * time.Minute)
			if err := c.call("status", nil, nil); err != nil {
				t.Fatal(err)
			}
			if c.next != 3 || (<-requests).T != "put" || (<-requests).T != "status" || (<-requests).T != "status" {
				t.Fatal("unexpected request sequence")
			}
		})
	}
}

func completedTransferControl(t *testing.T, dial transferControlDial) *client {
	t.Helper()
	old, requests := transferControlPeer(t, struct{}{})
	c, now := controlTestClient(t, old, dial)
	if err := c.call("get", nil, nil); err != nil {
		t.Fatal(err)
	}
	for range requests {
	}
	lanes, _ := streamPeers(t, 1)
	c.openLane = lanes.openLane
	if err := c.fileStreams("test", 1, nil, nil, func(net.Conn) error { return nil }); err != nil {
		t.Fatal(err)
	}
	// Include time spent on local verification after the data receipt.
	*now = now.Add(6 * time.Minute)
	return c
}

type transferControlProbe struct {
	net.Conn
	deadline     time.Time
	writes       int
	failDeadline bool
}

func (s *transferControlProbe) SetDeadline(d time.Time) error {
	s.deadline = d
	if s.failDeadline {
		return io.ErrClosedPipe
	}
	return s.Conn.SetDeadline(d)
}
func (s *transferControlProbe) Write(b []byte) (int, error) {
	s.writes++
	return s.Conn.Write(b)
}

func TestTransferControlDeadline(t *testing.T) {
	socket, seen := transferControlPeer(t, struct{}{})
	probe := &transferControlProbe{Conn: socket}
	cutoff := time.Now().Add(12 * time.Second)
	dials := 0
	c := completedTransferControl(t, func(ctx context.Context, path string, timeout time.Duration) (*client, error) {
		dials++
		if d, ok := ctx.Deadline(); !ok || !d.Equal(cutoff) {
			t.Fatal("deadline moved", d)
		}
		return &client{conn: probe, route: path}, nil
	})
	if err := c.conn.SetDeadline(cutoff); err != nil || dials != 0 {
		t.Fatal("setting deadline caused dial", err, dials)
	}
	if err := c.call("sync.put", nil, nil); err != nil || dials != 1 || !probe.deadline.Equal(cutoff) || (<-seen).T != "sync.put" {
		t.Fatal(err, dials, probe.deadline)
	}
}

func TestTransferControlFailClosed(t *testing.T) {
	for _, mode := range []string{"changed path", "wrong route", "used control", "dial error", "empty", "deadline error", "expired", "closed"} {
		t.Run(mode, func(t *testing.T) {
			one, two := net.Pipe()
			defer one.Close()
			defer two.Close()
			_ = one.SetWriteDeadline(time.Now().Add(2 * time.Second))
			probe := &transferControlProbe{Conn: one, failDeadline: mode == "deadline error"}
			dials, want := 0, 1
			c := completedTransferControl(t, func(ctx context.Context, path string, timeout time.Duration) (*client, error) {
				dials++
				next := &client{conn: probe, route: path}
				switch mode {
				case "wrong route":
					next.route += ".other"
				case "used control":
					next.next = 5
				case "dial error":
					return next, io.EOF
				case "empty":
					return nil, nil
				}
				return next, nil
			})
			switch mode {
			case "changed path":
				c.route += ".elsewhere"
				want = 0
			case "expired":
				if err := c.conn.SetDeadline(time.Now().Add(-time.Second)); err != nil {
					t.Fatal(err)
				}
				want = 0
			case "deadline error":
				if err := c.conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					t.Fatal(err)
				}
			case "closed":
				c.close()
				want = 0
			}
			if err := c.call("put", nil, nil); err == nil {
				t.Fatal("accepted unsafe renewal")
			}
			if err := c.call("status", nil, nil); err == nil || dials != want || probe.writes != 0 {
				t.Fatal("retried or sent to wrong control", err, dials, probe.writes)
			}
			if want != 0 && mode != "empty" {
				_ = two.SetReadDeadline(time.Now().Add(time.Second))
				if _, err := two.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
					t.Fatal("replacement leaked", err)
				}
			}
		})
	}
}

func TestTransferControlInterrupt(t *testing.T) {
	for _, mode := range []string{"dial", "late dial result", "pending reply"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			one, two := net.Pipe()
			defer one.Close()
			defer two.Close()
			probe := &transferControlProbe{Conn: one}
			c := completedTransferControl(t, func(ctx context.Context, path string, timeout time.Duration) (*client, error) {
				if mode != "pending reply" {
					cancel()
					select {
					case <-ctx.Done():
					case <-time.After(2 * time.Second):
						t.Fatal("cancellation missed the dial")
					}
					if mode == "dial" {
						return nil, ctx.Err()
					}
				}
				return &client{conn: probe, route: path}, nil
			})
			done := make(chan struct{})
			stop := context.AfterFunc(ctx, func() { c.close(); close(done) })
			defer stop()
			if mode == "pending reply" {
				go func() {
					_ = two.SetReadDeadline(time.Now().Add(2 * time.Second))
					req, err := proto.ReadMsg(two)
					if err != nil || req.T != "sync.project" || req.ID != 1 {
						t.Error("pending request", err, req.T)
					}
					cancel()
				}()
			}
			err := syncRequest(c, "sync.project", struct{}{}, nil, 3*time.Second, nil)
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("close blocked")
			}
			if err == nil || (mode == "pending reply") != (probe.writes > 0) || errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatal("lost cancellation", err, probe.writes)
			}
		})
	}
}

func TestTransferControlInjectedIsolation(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "")
	raw, peer := net.Pipe()
	defer raw.Close()
	defer peer.Close()
	c := &client{conn: raw, route: filepath.Join(t.TempDir(), "custom.sock")}
	c.watchTransferControl(c.route)
	if c.conn != raw {
		t.Fatal("in-memory dialer acquired Unix transport")
	}
	c.conn = newTransferControl(raw, c.route, nil, time.Now)
	defer c.close()
	if s := syncStorageFor(c); s.root != "" {
		t.Fatal("wrapped pipe acquired real cache")
	}
}
