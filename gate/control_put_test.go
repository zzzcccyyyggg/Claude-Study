package gate

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

// Record independent read deadlines as well as the combined idle setting.
func (p *pcDeadlinePipe) SetReadDeadline(at time.Time) error {
	err := p.Conn.SetReadDeadline(at)
	p.idle <- time.Until(at)
	return err
}

func pcLargePutFixture() proto.PutReq {
	return proto.PutReq{Path: "素材/大文件.bin", Size: station.ChunkSize + 1, Sha256: strings.Repeat("a7", 32)}
}

// Move the two directions forward six minutes while the asynchronous
// station digest is pending. A short read closes the connection. A stale
// write deadline also loses the reply even when the read is kept alive.
func expireEarlierPCBudgets(t *testing.T, pipe *pcDeadlinePipe) {
	t.Helper()
	select {
	case d := <-pipe.idle:
		if err := pipe.Conn.SetReadDeadline(time.Now().Add(d - 6*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if d < 30*time.Minute || d > 31*time.Minute {
			t.Errorf("pending put still has read budget %v", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no concurrent reader during put")
	}
	if err := pipe.Conn.SetWriteDeadline(time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
}

func TestPCLargePutWait(t *testing.T) {
	for _, result := range []string{"same", "copy", "transfer", "error"} {
		t.Run(result, func(t *testing.T) {
			c, peer, pc, pipe, _ := pcDeadlineControl(t)
			q := pcLargePutFixture()
			mustSend(t, pc, "put", 91, q)
			forward := mustRead(t, peer)
			var checked proto.PutReq
			if forward.ID == 0 || forward.ID == 91 || forward.T != "put" || forward.Decode(&checked) != nil ||
				checked.Xfer == "" || checked.Path != q.Path || checked.Sha256 != q.Sha256 || checked.Size != q.Size || len(checked.Data) != 0 {
				t.Fatalf("wrong registration: %+v", forward)
			}
			expireEarlierPCBudgets(t, pipe)
			kind := "reply"
			var answer any
			switch result {
			case "same":
				answer = proto.PutReply{Same: true}
			case "copy":
				answer = proto.PutReply{Done: true, From: "素材/原有.bin"}
			case "transfer":
				answer = proto.PutReply{Xfer: checked.Xfer, Chunk: station.ChunkSize, Conns: 2}
			case "error":
				kind, answer = "error", proto.ErrorBody{Code: "changed", Msg: "文件在传输期间已变化"}
			}
			want, err := proto.NewMsg(kind, forward.ID, answer)
			if err != nil {
				t.Fatal(err)
			}
			if err = proto.WriteMsg(peer, want); err != nil {
				t.Fatal(err)
			}
			reply := mustRead(t, pc)
			if reply.ID != 91 || reply.T != kind || !bytes.Equal(reply.Body, want.Body) {
				t.Fatalf("reply: %+v", reply)
			}
			requirePCBudget(t, pipe.write, 5*time.Second)
			requirePCBudget(t, pipe.idle, 5*time.Minute)
			c.replay.transfers.mu.Lock()
			slot := c.replay.transfers.slots[checked.Xfer]
			c.replay.transfers.mu.Unlock()
			if (slot != nil) != (result == "transfer") {
				t.Fatalf("unexpected transfer lease after %s", result)
			}
			mustSend(t, pc, "status", 92, struct{}{})
			next := mustRead(t, pc)
			if next.T != "reply" || next.ID != 92 {
				t.Fatalf("follow-up: %+v", next)
			}
			if op := mustRead(t, peer); op.T != "ping" {
				t.Fatalf("put repeated: %s", op.T)
			}
			mustSend(t, peer, "pong", 0, nil)
		})
	}
}

func TestPCLargePutConcurrent(t *testing.T) {
	c, peer, pc, pipe, _ := pcDeadlineControl(t)
	a, b := pcLargePutFixture(), pcLargePutFixture()
	b.Path = "素材/另一份.bin"
	mustSend(t, pc, "put", 91, a)
	first := mustRead(t, peer)
	expireEarlierPCBudgets(t, pipe)
	mustSend(t, pc, "put", 92, b)
	second := mustRead(t, peer)
	if first.T != "put" || second.T != "put" || first.ID == second.ID {
		t.Fatalf("forwarded registrations: %+v %+v", first, second)
	}
	expireEarlierPCBudgets(t, pipe)
	// Unsolicited station progress is not a PC registration reply. A
	// local status query must still run while both hashes are outstanding.
	mustSend(t, peer, "progress", first.ID, proto.Progress{Done: 1})
	mustSend(t, pc, "status", 93, struct{}{})
	if m := mustRead(t, pc); m.T != "reply" || m.ID != 93 {
		t.Fatalf("status blocked behind registrations: %+v", m)
	}
	requirePCBudget(t, pipe.write, 5*time.Minute)
	if m := mustRead(t, peer); m.T != "ping" {
		t.Fatalf("unexpected forward: %s", m.T)
	}
	mustSend(t, peer, "pong", 0, nil)
	expireEarlierPCBudgets(t, pipe)
	mustSend(t, peer, "error", second.ID, proto.ErrorBody{Code: "exists", Msg: "已有文件"})
	if m := mustRead(t, pc); m.T != "error" || m.ID != 92 {
		t.Fatalf("out-of-order rejection: %+v", m)
	}
	requirePCBudget(t, pipe.write, 5*time.Second)
	// The first put keeps the extended read window through unrelated
	// traffic. Neither its request nor its result is replayed.
	mustSend(t, pc, "jobs", 94, struct{}{})
	req := mustRead(t, peer)
	if req.T != "jobs" || req.ID == first.ID || req.ID == second.ID {
		t.Fatalf("jobs: %+v", req)
	}
	mustSend(t, peer, "reply", req.ID, map[string]any{"jobs": []proto.ActiveJob{}})
	if m := mustRead(t, pc); m.T != "reply" || m.ID != 94 {
		t.Fatalf("jobs: %+v", m)
	}
	requirePCBudget(t, pipe.write, 5*time.Minute)
	expireEarlierPCBudgets(t, pipe)
	mustSend(t, peer, "reply", first.ID, proto.PutReply{Same: true})
	if m := mustRead(t, pc); m.T != "reply" || m.ID != 91 || string(m.Body) != `{"same":true}` {
		t.Fatalf("first registration: %+v", m)
	}
	requirePCBudget(t, pipe.write, 5*time.Second)
	requirePCBudget(t, pipe.idle, 5*time.Minute)
	g := c.replay.peer
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.pending) != 0 || g.nextID != 3 {
		t.Fatalf("pending=%d forwarded=%d", len(g.pending), g.nextID)
	}
}

func TestPCLargePutDisconnect(t *testing.T) {
	for _, side := range []string{"pc", "station"} {
		t.Run(side, func(t *testing.T) {
			c, peer, pc, pipe, done := pcDeadlineControl(t)
			mustSend(t, pc, "put", 91, pcLargePutFixture())
			req := mustRead(t, peer)
			expireEarlierPCBudgets(t, pipe)
			if side == "pc" {
				// No station reply is needed to wake a disconnected reader.
				_ = pc.Close()
			} else {
				_ = peer.Close()
				var fault proto.ErrorBody
				if got := mustRead(t, pc); got.ID != 91 || got.T != "error" || got.Decode(&fault) != nil || fault.Code != "offline" {
					t.Fatalf("station disconnect: %+v", got)
				}
				requirePCBudget(t, pipe.write, 5*time.Second)
				requirePCBudget(t, pipe.idle, 5*time.Minute)
				_ = pc.Close()
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("registration worker stuck after disconnect")
			}
			g := c.replay.peer
			g.mu.Lock()
			released := len(g.pending) == 0 && g.nextID == 1
			g.mu.Unlock()
			if !released {
				t.Fatal("registration leaked or repeated")
			}
			if side == "pc" {
				next, _ := controlConn(t, c)
				mustSend(t, next, "jobs", 91, struct{}{})
				live := mustRead(t, peer)
				if live.ID == req.ID || live.T != "jobs" {
					t.Fatalf("message alias: %+v", live)
				}
				mustSend(t, peer, "reply", req.ID, proto.PutReply{Same: true})
				mustSend(t, peer, "reply", live.ID, map[string]any{"jobs": []proto.ActiveJob{}})
				if got := mustRead(t, next); got.ID != 91 || got.T != "reply" || string(got.Body) != `{"jobs":[]}` {
					t.Fatalf("late reply leaked onto new connection: %+v", got)
				}
			}
		})
	}
}

func TestPCLargePutClassifier(t *testing.T) {
	for _, tc := range []struct {
		size int64
		want bool
	}{
		{-1, false}, {0, false}, {station.InlineBytes, false}, {station.InlineBytes + 1, true},
		{65536 << 30, true}, {(65536 << 30) + 1, false},
	} {
		q := pcLargePutFixture()
		q.Force, q.Size = true, tc.size
		m, err := proto.NewMsg("put", 7, q)
		if err != nil || largePCPut(m) != tc.want {
			t.Fatalf("size=%d %v", tc.size, err)
		}
	}
	q := pcLargePutFixture()
	valid, _ := proto.NewMsg("put", 7, q)
	if largePCPut(proto.Msg{T: "put", Body: valid.Body}) || largePCPut(proto.Msg{T: "get", ID: 7, Body: valid.Body}) {
		t.Fatal("wrong registration kind or zero ID")
	}
	for _, extra := range []string{
		`,"data":"YWJj"`, `,"xfer":"pc-chosen"`, `,"tool":"other"`, `,"size":1024`,
		`,"SIZE":1000000000`, `,"force":null`, `,"other":false`, strings.Repeat(" ", 8192),
	} {
		m := valid
		m.Body = []byte(strings.TrimSuffix(string(m.Body), "}") + extra + "}")
		if largePCPut(m) {
			t.Fatalf("extra field accepted: %.50s", extra)
		}
	}
	for _, field := range []string{"empty", "protected", "directory", "parent", "uppercase", "bad-hash", "short-hash"} {
		q := pcLargePutFixture()
		switch field {
		case "empty":
			q.Path = ""
		case "protected":
			q.Path = "素材"
		case "directory":
			q.Path = "素材/sub/"
		case "parent":
			q.Path = "素材/../file"
		case "uppercase":
			q.Sha256 = strings.ToUpper(q.Sha256)
		case "bad-hash":
			q.Sha256 = strings.Repeat("z", 64)
		case "short-hash":
			q.Sha256 = q.Sha256[:63]
		}
		m, _ := proto.NewMsg("put", 7, q)
		if largePCPut(m) {
			t.Fatalf("invalid registration gets long wait: %s", field)
		}
	}
}

func TestPCShortPutIdle(t *testing.T) {
	_, peer, pc, pipe, done := pcDeadlineControl(t)
	inline := proto.PutReq{Path: "素材/空文件", Sha256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}
	mustSend(t, pc, "put", 41, inline)
	req := mustRead(t, peer)
	requirePCBudget(t, pipe.idle, 5*time.Minute)
	mustSend(t, peer, "reply", req.ID, proto.PutReply{Done: true})
	if result := mustRead(t, pc); result.T != "reply" || result.ID != 41 {
		t.Fatal(result)
	}
	requirePCBudget(t, pipe.write, 5*time.Minute)
	if err := pipe.Conn.SetReadDeadline(time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ordinary idle budget was lost")
	}
}
