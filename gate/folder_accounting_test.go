package gate

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

// These counters observe the PC end independently of the gate. Only frames
// exchanged after xfer.pc enter this comparison.
func sendAccountFrame(t *testing.T, pc net.Conn, kind string, body any, payload []byte) int64 {
	t.Helper()
	m, err := proto.NewMsg(kind, 0, body)
	if err != nil {
		t.Fatal(err)
	}
	var wire bytes.Buffer
	if err := proto.WriteMsg(&wire, m); err != nil {
		t.Fatal(err)
	}
	wire.Write(payload)
	n, err := wire.WriteTo(pc)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func readAccountFrame(t *testing.T, pc net.Conn, kind string) (proto.Msg, int64) {
	t.Helper()
	var wire bytes.Buffer
	m, err := proto.ReadMsg(io.TeeReader(pc, &wire))
	if err != nil || m.T != kind || m.ID != 0 {
		t.Fatal(kind, m.T, m.ID, err)
	}
	return m, int64(wire.Len())
}

func trackAccountFile(t *testing.T, c *control, token, kind string, size int64, lanes int) {
	t.Helper()
	// Registration time must not depress the measured transfer rate.
	q := uploadRequest{ID: "素材/" + token, Size: size, folder: kind, lanes: lanes}
	if _, err := c.replay.transfers.track(token, q, time.Now().Add(-40*time.Second)); err != nil {
		t.Fatal(err)
	}
}

func openAccountLane(t *testing.T, c *control, token string, index int) (net.Conn, <-chan struct{}) {
	t.Helper()
	pc, done := controlConn(t, c)
	mustSend(t, pc, "xfer.pc", 0, proto.XferAttach{Xfer: token, N: index})
	return pc, done
}

func finishAccountFile(t *testing.T, peer net.Conn, token string, done <-chan struct{}) {
	t.Helper()
	id, _ := localTestSlice(t, peer, token, "release")
	mustSend(t, peer, "reply", id, struct{}{})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("data handler did not finish")
	}
}

func expectAccountStat(t *testing.T, r *Replay, kind string, want int64) {
	t.Helper()
	stat := r.LocalStatus().LastXfer
	if stat == nil || stat.Kind != kind || stat.Bytes != want || stat.Ms < 1 || stat.Ms >= 30000 {
		t.Fatalf("last_xfer=%+v, want %s %d bytes since first lane", stat, kind, want)
	}
	if _, err := time.Parse(time.RFC3339, stat.At); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s %d bytes", kind, stat.Bytes)
}

func TestFolderAccountingResume(t *testing.T) {
	c, peer := testControlPeer(t)
	const token = "resume"
	trackAccountFile(t, c, token, "put", station.ChunkSize+1, 1)
	pc, done := openAccountLane(t, c, token, 0)
	// All but the final byte was already present at the station.
	part := []byte("x")
	digest := fmt.Sprintf("%x", sha256.Sum256(part))
	n := sendAccountFrame(t, pc, "chunk", proto.ChunkHdr{I: 1, Sha256: digest}, part)
	id, written := localTestSlice(t, peer, token, "write")
	if written.Index != 1 || !bytes.Equal(written.Data, part) {
		t.Fatal("wrong tail")
	}
	mustSend(t, peer, "reply", id, struct{}{})
	readAccountFrame(t, pc, "ok")
	n += sendAccountFrame(t, pc, "commit", struct{}{}, nil)
	id, _ = localTestSlice(t, peer, token, "commit")
	mustSend(t, peer, "progress", id, proto.Progress{Done: 1})
	readAccountFrame(t, pc, "progress")
	mustSend(t, peer, "reply", id, struct{}{})
	readAccountFrame(t, pc, "ok")
	finishAccountFile(t, peer, token, done)
	expectAccountStat(t, c.replay, "put", n)
	// The public status reply must carry the same byte count.
	status, _ := controlConn(t, c)
	mustSend(t, status, "status", 77, struct{}{})
	reply := mustRead(t, status)
	var s proto.PcStatus
	if reply.ID != 77 || reply.T != "reply" || reply.Decode(&s) != nil || s.LastXfer == nil || *s.LastXfer != *c.replay.LocalStatus().LastXfer {
		t.Fatal(reply.T, s.LastXfer)
	}
}

func TestFolderAccountingCompressedPut(t *testing.T) {
	c, peer := testControlPeer(t)
	const token = "compress-upload"
	data := bytes.Repeat([]byte("q"), station.InlineBytes+1)
	wire := compressChunk(data)
	if len(wire) == 0 || len(wire) >= len(data) {
		t.Fatal("fixture did not compress")
	}
	trackAccountFile(t, c, token, "put", int64(len(data)), 1)
	pc, done := openAccountLane(t, c, token, 0)
	head := proto.ChunkHdr{I: 0, Sha256: fmt.Sprintf("%x", sha256.Sum256(data)), Z: "zlib", N: len(wire)}
	n := sendAccountFrame(t, pc, "chunk", head, wire)
	id, written := localTestSlice(t, peer, token, "write")
	if written.Index != 0 || !bytes.Equal(written.Data, data) || written.SHA256 != head.Sha256 {
		t.Fatal("station did not receive the complete uncompressed block")
	}
	mustSend(t, peer, "reply", id, struct{}{})
	readAccountFrame(t, pc, "ok")
	n += sendAccountFrame(t, pc, "commit", struct{}{}, nil)
	id, _ = localTestSlice(t, peer, token, "commit")
	mustSend(t, peer, "reply", id, struct{}{})
	readAccountFrame(t, pc, "ok")
	finishAccountFile(t, peer, token, done)
	expectAccountStat(t, c.replay, "put", n)
}

func TestFolderAccountingCompressedGet(t *testing.T) {
	c, peer := testControlPeer(t)
	const token = "compressed"
	data := bytes.Repeat([]byte("q"), station.InlineBytes+1)
	trackAccountFile(t, c, token, "get", int64(len(data)), 1)
	pc, done := openAccountLane(t, c, token, 0)
	sendAccountFrame(t, pc, "want", map[string]any{"i": 0, "z": "zlib"}, nil)
	id, requested := localTestSlice(t, peer, token, "read")
	if requested.Offset != 0 || requested.Index != 0 {
		t.Fatal(requested)
	}
	mustSend(t, peer, "reply", id, station.FileSlice{Data: data})
	m, n := readAccountFrame(t, pc, "chunk")
	var h proto.ChunkHdr
	if m.Decode(&h) != nil || h.Z != "zlib" || h.N <= 0 || h.N >= len(data) {
		t.Fatal(h)
	}
	if _, err := io.ReadFull(pc, make([]byte, h.N)); err != nil {
		t.Fatal(err)
	}
	n += int64(h.N)
	sendAccountFrame(t, pc, "sum", struct{}{}, nil)
	id, _ = localTestSlice(t, peer, token, "sum")
	mustSend(t, peer, "progress", id, proto.Progress{Done: 123})
	_, p := readAccountFrame(t, pc, "progress")
	mustSend(t, peer, "reply", id, proto.SumReply{Size: int64(len(data)), Sha256: fmt.Sprintf("%x", sha256.Sum256(data))})
	_, result := readAccountFrame(t, pc, "ok")
	finishAccountFile(t, peer, token, done)
	expectAccountStat(t, c.replay, "get", n+p+result)
}

func TestFolderAccountingConcurrent(t *testing.T) {
	c, peer := testControlPeer(t)
	const size = station.ChunkSize + 1
	trackAccountFile(t, c, "one", "put", size, 2)
	trackAccountFile(t, c, "two", "get", size, 1)
	first, done1 := openAccountLane(t, c, "one", 0)
	second, done2 := openAccountLane(t, c, "one", 1)
	other, done3 := openAccountLane(t, c, "two", 0)

	// Transfer one uses a second lane for its one remaining byte. The
	// final operation can complete while this lane is still open.
	last := []byte{1}
	chunk := proto.ChunkHdr{I: 1, Sha256: fmt.Sprintf("%x", sha256.Sum256(last))}
	n := sendAccountFrame(t, second, "chunk", chunk, last)
	id, _ := localTestSlice(t, peer, "one", "write")
	mustSend(t, peer, "reply", id, struct{}{})
	readAccountFrame(t, second, "ok")
	n += sendAccountFrame(t, first, "commit", struct{}{}, nil)
	id, _ = localTestSlice(t, peer, "one", "commit")
	mustSend(t, peer, "reply", id, struct{}{})
	readAccountFrame(t, first, "ok")
	select {
	case <-done1:
	case <-time.After(3 * time.Second):
		t.Fatal("commit lane held by idle lane")
	}
	if stat := c.replay.LocalStatus().LastXfer; stat != nil {
		t.Fatalf("reported before last lane: %+v", stat)
	}

	// The second download already has all its blocks. Only the sum reply
	// contributes bytes in its direction.
	sendAccountFrame(t, other, "sum", struct{}{}, nil)
	id, _ = localTestSlice(t, peer, "two", "sum")
	mustSend(t, peer, "reply", id, proto.SumReply{Size: size, Sha256: fmt.Sprintf("%x", sha256.Sum256(nil))})
	_, bytes2 := readAccountFrame(t, other, "ok")
	finishAccountFile(t, peer, "two", done3)
	expectAccountStat(t, c.replay, "get", bytes2)
	second.Close()
	finishAccountFile(t, peer, "one", done2)
	expectAccountStat(t, c.replay, "put", n)
}

func TestFolderAccountingIdleAndEmpty(t *testing.T) {
	c, peer := testControlPeer(t)
	keep := proto.XferStat{Kind: "get", Bytes: 345, Ms: 8, At: "2026-01-01T00:00:00Z"}
	c.replay.State.LastXfer = &keep
	pc, _ := controlConn(t, c)
	const file = "素材/空.txt"
	hash := fmt.Sprintf("%x", sha256.Sum256(nil))
	for _, tt := range []struct {
		kind           string
		request, reply any
	}{
		{"put", proto.PutReq{Path: file, Sha256: hash}, proto.PutReply{Done: true}},
		{"get", proto.GetReq{Path: file}, proto.GetReply{Sha256: hash}},
		{"put", pcLargePutFixture(), proto.PutReply{Same: true}},
	} {
		mustSend(t, pc, tt.kind, 81, tt.request)
		m := mustRead(t, peer)
		if m.T != tt.kind {
			t.Fatalf("expected %s, got %s", tt.kind, m.T)
		}
		mustSend(t, peer, "reply", m.ID, tt.reply)
		if got := mustRead(t, pc); got.ID != 81 || got.T != "reply" {
			t.Fatal(got.ID, got.T)
		}
		if got := c.replay.LocalStatus().LastXfer; got == nil || *got != keep {
			t.Fatal("inline or reused result changed last_xfer", got)
		}
	}
	trackAccountFile(t, c, "idle", "put", station.ChunkSize, 1)
	lane, done := openAccountLane(t, c, "idle", 0)
	lane.Close()
	finishAccountFile(t, peer, "idle", done)
	if got := c.replay.LocalStatus().LastXfer; got == nil || *got != keep {
		t.Fatal("idle attachment changed last_xfer", got)
	}
}

func TestFolderAccountingInterrupted(t *testing.T) {
	c, peer := testControlPeer(t)
	const token = "partial"
	trackAccountFile(t, c, token, "put", station.InlineBytes+1, 1)
	lane, done := openAccountLane(t, c, token, 0)
	// Dropping a stream is distinct from publishing a file. The station
	// must see only release, while the PC submitted a frame and a prefix.
	payload := make([]byte, station.InlineBytes+1)
	head := proto.ChunkHdr{I: 0, Sha256: fmt.Sprintf("%x", sha256.Sum256(payload))}
	n := sendAccountFrame(t, lane, "chunk", head, payload[:11])
	lane.Close()
	finishAccountFile(t, peer, token, done)
	expectAccountStat(t, c.replay, "put", n)
}

func TestFolderAccountingShortWrite(t *testing.T) {
	c, peer := testControlPeer(t)
	const token = "partial-download"
	payload := bytes.Repeat([]byte("x"), station.InlineBytes+1)
	trackAccountFile(t, c, token, "get", int64(len(payload)), 1)
	lane, done := openAccountLane(t, c, token, 0)
	sendAccountFrame(t, lane, "want", map[string]int{"i": 0}, nil)
	id, _ := localTestSlice(t, peer, token, "read")
	mustSend(t, peer, "reply", id, station.FileSlice{Data: payload})
	_, n := readAccountFrame(t, lane, "chunk")
	// The writer on the other side of net.Pipe returns eleven bytes
	// and an error when the PC stops reading before the block ends.
	buf := make([]byte, 11)
	if _, err := io.ReadFull(lane, buf); err != nil || !bytes.Equal(buf, payload[:len(buf)]) {
		t.Fatal(buf, err)
	}
	lane.Close()
	finishAccountFile(t, peer, token, done)
	expectAccountStat(t, c.replay, "get", n+int64(len(buf)))
}

func TestFolderAccountingLocalUpload(t *testing.T) {
	c, peer := testControlPeer(t)
	data := make([]byte, station.InlineBytes+1)
	token, id, out := startLocalTestPut(t, t.Context(), c.replay, peer, data)
	mustSend(t, peer, "reply", id, proto.PutReply{Xfer: token, Chunk: station.ChunkSize, Conns: 1, Have: [][2]int{{0, 0}}})
	id, _ = localTestSlice(t, peer, token, "commit")
	mustSend(t, peer, "reply", id, struct{}{})
	result := finishLocalTestPut(t, c.replay, peer, token, out)
	if result.err != nil {
		t.Fatal(result.err)
	}
	expectAccountStat(t, c.replay, "put", int64(len(data)))
}
