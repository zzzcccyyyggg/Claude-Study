package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

// Only the original socket expires. Each pipe checks that IDs start at 1.
// Advance the client clock just after the selected control reply, so that
// the next local scan, digest or verification takes six virtual minutes.
func longLocalRead(t *testing.T, cut int, replies ...any) (*client, func() []proto.Msg) {
	t.Helper()
	old, first := transferControlPeer(t, replies[:cut]...)
	var second <-chan proto.Msg
	var path string
	c, now := controlTestClient(t, old, func(ctx context.Context, socket string, timeout time.Duration) (*client, error) {
		if path != "" {
			t.Fatal("second dial after one idle period")
		}
		path = socket
		var next net.Conn
		next, second = transferControlPeer(t, replies[cut:]...)
		return &client{conn: next, route: socket}, nil
	})
	if cut == 0 {
		*now = now.Add(6 * time.Minute)
	} else {
		advanced := false
		c.conn.(*transferControl).now = func() time.Time {
			sample := *now
			if !advanced && c.next == uint64(cut) {
				advanced = true
				*now = now.Add(6 * time.Minute)
			}
			return sample
		}
	}
	return c, func() []proto.Msg {
		t.Helper()
		if path != c.route || second == nil {
			t.Fatalf("renewed path %q, want %q", path, c.route)
		}
		var seen []proto.Msg
		for _, ch := range []<-chan proto.Msg{first, second} {
			for m := range ch {
				seen = append(seen, m)
			}
		}
		if len(seen) != len(replies) || c.next != uint64(len(replies)-cut) {
			t.Fatal("control sequence", len(seen), c.next)
		}
		return seen
	}
}

func TestTransferScanProject(t *testing.T) {
	for _, tc := range []struct {
		name        string
		cut         int
		need, large bool
	}{
		{"before status", 0, false, false},
		{"inline pre-read", 4, true, false},
		{"large pre-read", 4, true, true},
		{"final verification", 4, false, false},
		{"verification after grant", 5, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, store := syncAdmissionSource(t)
			data := []byte("synthetic")
			if tc.large {
				data = bytes.Repeat([]byte("z"), vmproto.MaxSyncInline+1)
				syncTestFile(t, root, "message.txt", data)
			}
			plan := vmproto.ProjectSyncResult{Done: true}
			if tc.need {
				plan.Next = 1
				plan.Items = []vmproto.ProjectSyncItem{{Kind: "need", Value: digestBytes(data)}}
			}
			replies := []any{syncReadyReply("running").Body, struct{}{}, struct{}{}, plan}
			ops := []string{"status", "begin", "manifest", "plan"}
			if tc.need {
				if tc.large {
					replies = append(replies, syncPutReply{Same: true})
					ops = append(ops, "sync.put")
				} else {
					replies = append(replies, struct{}{})
					ops = append(ops, "blob")
				}
			}
			replies = append(replies, vmproto.ProjectSyncResult{Done: true})
			ops = append(ops, "commit")
			c, observed := longLocalRead(t, tc.cut, replies...)
			r := syncTestRoute(store.slot)
			r.base, r.pinned = c.route, true
			store.route = syncCacheRoute(c.route, store.slot)
			c.openLane = func(string, int) (net.Conn, error) { return nil, errors.New("unexpected lane") }
			if _, err := capturePCStdout(t, func() error { return r.runSyncAt(c, []string{root}, true, store) }); err != nil {
				t.Fatal(err)
			}
			var id string
			for i, m := range observed() {
				if i == 0 {
					if m.T != "status" {
						t.Fatal("missing admission", m.T)
					}
					continue
				}
				var q vmproto.ProjectSyncRequest
				if m.Decode(&q) != nil || q.Project != "demo" || len(q.ID) != 32 {
					t.Fatalf("invalid request %s", m.T)
				}
				if i == 1 {
					id = q.ID
				}
				op := m.T
				if m.T == "sync.project" {
					op = q.Op
				}
				if op != ops[i] || q.ID != id {
					t.Fatal("operation changed or repeated", i, op, q.ID)
				}
			}
		})
	}
}

func TestTransferScanLocalTree(t *testing.T) {
	root := t.TempDir()
	syncTestFile(t, root, "x", []byte("tiny"))
	c, observed := longLocalRead(t, 0, proto.PutReply{Done: true})
	if _, err := capturePCStdout(t, func() error { return runPut(c, []string{"-r", root, "folder"}, true) }); err != nil {
		t.Fatal(err)
	}
	m := observed()[0]
	var q proto.PutReq
	if m.T != "put" || m.Decode(&q) != nil || q.Path != "folder/x" || string(q.Data) != "tiny" {
		t.Fatal("wrong recursive upload", m.T, q.Path)
	}
}

func TestTransferScanQuotaDigest(t *testing.T) {
	const size = 256 << 20
	path := syncTestFile(t, t.TempDir(), "large", nil)
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
	c, observed := longLocalRead(t, 1, proto.PcStatus{LimitMB: 512}, proto.PutReply{Same: true})
	if _, err := putSharedFile(c, path, "large", false); err != nil {
		t.Fatal(err)
	}
	msg := observed()
	var q proto.PutReq
	if msg[0].T != "status" || msg[1].T != "put" || msg[1].Decode(&q) != nil || q.Path != "large" || q.Size != size || len(q.Sha256) != 64 || len(q.Data) != 0 {
		t.Fatal("incorrect quota or registration", q.Path, q.Size)
	}
}

func TestTransferScanDoesNotRetryUnknownOutcome(t *testing.T) {
	for _, mode := range []string{"precheck failed", "data reply lost", "control reply lost"} {
		t.Run(mode, func(t *testing.T) {
			var reply any
			if mode == "data reply lost" {
				reply = struct{}{}
			}
			old, seen := transferControlPeer(t, reply)
			c, now := controlTestClient(t, old, func(context.Context, string, time.Duration) (*client, error) {
				t.Fatal("unknown outcome caused a dial")
				return nil, io.EOF
			})
			switch mode {
			case "precheck failed":
				if err := precheckRoom(c, "large", 256<<20); err != nil {
					t.Fatal(err)
				}
			case "data reply lost":
				if err := c.call("put", nil, nil); err != nil {
					t.Fatal(err)
				}
				lanes, _ := streamPeers(t, 1)
				c.openLane = lanes.openLane
				if err := c.fileStreams("test", 1, nil, nil, func(net.Conn) error { return io.ErrUnexpectedEOF }); !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Fatal(err)
				}
			case "control reply lost":
				if err := c.call("put", nil, nil); err == nil {
					t.Fatal("missing registration receipt accepted")
				}
			}
			for range seen {
			}
			*now = now.Add(6 * time.Minute)
			source := syncTestFile(t, t.TempDir(), "file", bytes.Repeat([]byte("A"), station.InlineBytes+1))
			if _, err := putSharedFile(c, source, "new", false); err == nil {
				t.Fatal("continued on failed control")
			}
		})
	}
}

func TestTransferScanOperationScope(t *testing.T) {
	for _, mode := range []string{"different command", "different sync operation", "failed scan"} {
		t.Run(mode, func(t *testing.T) {
			raw, seen := transferControlPeer(t, struct{}{}, struct{}{})
			socket := &transferControlProbe{Conn: raw}
			c, now := controlTestClient(t, socket, func(context.Context, string, time.Duration) (*client, error) {
				t.Fatal("unrelated request acquired a new control")
				return nil, io.EOF
			})
			*now = now.Add(6 * time.Minute)
			first, second := "status", "put"
			var body any
			switch mode {
			case "different command":
				c.afterLocalRead("put")
			case "different sync operation":
				c.afterLocalRead("sync.project/blob")
				first, second = "sync.project", "sync.project"
				body = vmproto.ProjectSyncRequest{Op: "abort"}
			case "failed scan":
				r := syncTestRoute(2)
				r.base, r.pinned = c.route, true
				store := syncStorage{root: t.TempDir(), slot: 2, route: syncCacheRoute(c.route, 2)}
				if err := r.runSyncAt(c, []string{t.TempDir() + ".missing"}, true, store); err == nil {
					t.Fatal("invalid project")
				}
			}
			cutoff := time.Now().Add(5 * time.Second)
			if err := c.conn.SetDeadline(cutoff); err != nil {
				t.Fatal(err)
			}
			if err := c.call(first, body, nil); err != nil || !socket.deadline.Equal(cutoff) {
				t.Fatal(err, socket.deadline)
			}
			*now = now.Add(6 * time.Minute)
			if err := c.call(second, vmproto.ProjectSyncRequest{Op: "blob"}, nil); err != nil {
				t.Fatal(err)
			}
			if (<-seen).T != first || (<-seen).T != second || c.next != 2 {
				t.Fatal("operation sequence")
			}
		})
	}
}

func TestTransferScanBeforeDial(t *testing.T) {
	for _, mode := range []string{"expired deadline", "interrupted", "dial failed"} {
		t.Run(mode, func(t *testing.T) {
			raw, peer := net.Pipe()
			defer peer.Close()
			calls, want := 0, 0
			c, now := controlTestClient(t, raw, func(context.Context, string, time.Duration) (*client, error) {
				calls++
				return nil, io.EOF
			})
			switch mode {
			case "expired deadline":
				if err := c.conn.SetDeadline(time.Now().Add(-time.Second)); err != nil {
					t.Fatal(err)
				}
			case "interrupted":
				c.close()
			case "dial failed":
				want = 1
			}
			*now = now.Add(6 * time.Minute)
			file := syncTestFile(t, t.TempDir(), "input", []byte("file"))
			for range 2 {
				if _, err := putSharedFile(c, file, "out", false); err == nil {
					t.Fatal("continued after failed preparation")
				}
			}
			if calls != want {
				t.Fatal("unexpected retry count", calls)
			}
		})
	}
}

func TestTransferScanUnconfirmedCommitKeepsTransaction(t *testing.T) {
	root, store := syncAdmissionSource(t)
	c, observed := longLocalRead(t, 4, syncReadyReply("running").Body, struct{}{}, struct{}{}, vmproto.ProjectSyncResult{Done: true}, nil)
	r := syncTestRoute(store.slot)
	r.base, r.pinned = c.route, true
	store.route = syncCacheRoute(c.route, store.slot)
	if err := r.runSyncAt(c, []string{root}, true, store); !syncOffline(err) {
		t.Fatal("unconfirmed commit", err)
	}
	requests := observed()
	var begin, commit vmproto.ProjectSyncRequest
	if requests[1].Decode(&begin) != nil || requests[4].Decode(&commit) != nil || begin.Op != "begin" || commit.Op != "commit" || begin.ID != commit.ID {
		t.Fatal("transaction changed")
	}
	if saved, err := os.ReadFile(store.txPath("demo")); err != nil || len(saved) != 32 || string(saved) != commit.ID {
		t.Fatal("lost transaction after one commit", err)
	}
}
