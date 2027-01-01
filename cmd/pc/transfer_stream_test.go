package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

func streamPeers(t *testing.T, count int) (*client, []net.Conn) {
	t.Helper()
	lanes := make([]net.Conn, count)
	peers := make([]net.Conn, count)
	for i := range lanes {
		lanes[i], peers[i] = net.Pipe()
	}
	t.Cleanup(func() { closeTransferLanes(lanes); closeTransferLanes(peers) })
	opened := make([]bool, count)
	c := &client{openLane: func(token string, n int) (net.Conn, error) {
		if token != "test" || n < 0 || n >= count || opened[n] {
			return nil, errors.New("unexpected lane")
		}
		opened[n] = true
		return lanes[n], nil
	}}
	return c, peers
}

func TestTransferLostFinalBlockUsesSurvivingLane(t *testing.T) {
	c, _ := streamPeers(t, 3)
	var attempts atomic.Int32
	var dropped, finished net.Conn
	// One block, three live connections. Even a lane with no initial work
	// has to be usable after the only outstanding block loses its reply.
	err := c.fileStreams("test", 3, []int{5}, func(l net.Conn, index int) error {
		if index != 5 {
			return errors.New("wrong block")
		}
		if attempts.Add(1) == 1 {
			dropped = l
			return io.ErrUnexpectedEOF
		}
		if l == dropped {
			return errors.New("used a dropped lane")
		}
		return nil
	}, func(l net.Conn) error { finished = l; return nil })
	if err != nil || attempts.Load() != 2 || finished == nil || finished == dropped {
		t.Fatalf("%v attempts %d", err, attempts.Load())
	}
}

func TestTransferStreamsErrorsAndCommit(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		block, finish        error
		wantWork, wantFinish int32
	}{
		{"all lanes lost", io.EOF, nil, 3, 0},
		{"refused", errors.New("chunk mismatch"), nil, 1, 0},
		{"commit reply lost", nil, io.ErrClosedPipe, 1, 1},
		{"commit refused", nil, errors.New("denied"), 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := streamPeers(t, 3)
			var starts, ends atomic.Int32
			e := c.fileStreams("test", 3, []int{11}, func(l net.Conn, i int) error { starts.Add(1); return tc.block }, func(l net.Conn) error { ends.Add(1); return tc.finish })
			if e == nil || starts.Load() != tc.wantWork || ends.Load() != tc.wantFinish {
				t.Fatal(e, starts.Load(), ends.Load())
			}
			if tc.finish != nil && !errors.Is(e, tc.finish) {
				t.Fatal("lost cause", e)
			}
		})
	}
	c, _ := streamPeers(t, 4)
	var mu sync.Mutex
	seen := make(map[int]int)
	done := 0
	open := c.openLane
	c.openLane = func(token string, i int) (net.Conn, error) {
		if i == 2 {
			return nil, io.EOF
		}
		return open(token, i)
	}
	e := c.fileStreams("test", 4, []int{0, 1, 2, 3, 4, 5}, func(l net.Conn, i int) error {
		mu.Lock()
		defer mu.Unlock()
		seen[i]++
		if i == 1 && seen[i] == 1 {
			return io.EOF
		}
		return nil
	}, func(l net.Conn) error { done++; return nil })
	if e != nil || done != 1 || len(seen) != 6 || seen[1] != 2 {
		t.Fatal(e, done, seen)
	}
	for i, n := range seen {
		if i != 1 && n != 1 {
			t.Fatal(i, n)
		}
	}
}

func TestTransferZlibExactPayload(t *testing.T) {
	b := bytes.Repeat([]byte("7777aaaa"), 16385)
	z := tryZlib(b)
	if len(z) == 0 || len(z)*10 > len(b)*9 || tryZlib([]byte{1, 2}) != nil {
		t.Fatal("compression policy")
	}
	for _, tc := range []struct {
		name    string
		wire    []byte
		codec   string
		n, size int
		sum     string
		ok      bool
	}{
		{"zlib", z, "zlib", len(z), len(b), digestBytes(b), true},
		{"plain", b, "", 0, len(b), digestBytes(b), true},
		{"suffix", append(slices.Clone(z), 0), "zlib", len(z) + 1, len(b), digestBytes(b), false},
		{"second stream", append(slices.Clone(z), z...), "zlib", 2 * len(z), len(b), digestBytes(b), false},
		{"truncated", z[:len(z)-1], "zlib", len(z) - 1, len(b), digestBytes(b), false},
		{"short output", z, "zlib", len(z), len(b) + 1, digestBytes(b), false},
		{"overlong output", z, "zlib", len(z), len(b) - 1, digestBytes(b), false},
		{"wrong digest", z, "zlib", len(z), len(b), digestBytes([]byte{1}), false},
		{"bad compressed length", nil, "zlib", len(b) + 1, len(b), digestBytes(b), false},
		{"unexpected n", nil, "", 1, len(b), digestBytes(b), false},
		{"bad codec", nil, "other", len(z), len(b), digestBytes(b), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, p := net.Pipe()
			defer a.Close()
			go func() { defer p.Close(); _, _ = p.Write(tc.wire) }()
			got, e := decodeChunkData(a, proto.ChunkHdr{I: 0, N: tc.n, Z: tc.codec, Sha256: tc.sum}, tc.size)
			if (e == nil) != tc.ok || tc.ok && !bytes.Equal(got, b) {
				t.Fatalf("len %d err %v", len(got), e)
			}
		})
	}
}

func TestTransferReplyValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   uint64
		kind string
		body any
		ok   bool
	}{
		{"progress", 0, "progress", proto.Progress{Done: 5}, true},
		{"negative", 0, "progress", proto.Progress{Done: -1}, false},
		{"no counter", 0, "progress", struct{}{}, false},
		{"foreign", 8, "ok", struct{}{}, false},
		{"unexpected", 0, "done", struct{}{}, false},
		{"refusal", 0, "error", proto.ErrorBody{Code: "quota", Msg: "full"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, p := net.Pipe()
			defer a.Close()
			go func() {
				defer p.Close()
				m, _ := proto.NewMsg(tc.kind, tc.id, tc.body)
				_ = proto.WriteMsg(p, m)
				_ = transferFrame(p, "ok", struct{}{})
			}()
			var counters []int64
			e := receiveTransfer(a, "ok", &struct{}{}, 5, func(n int64) { counters = append(counters, n) })
			if (e == nil) != tc.ok || tc.ok && !slices.Equal(counters, []int64{5}) {
				t.Fatal(e, counters)
			}
			if tc.kind == "error" {
				var remote *remoteError
				if !errors.As(e, &remote) || remote.Code != "quota" {
					t.Fatal(e)
				}
			}
		})
	}
}

func TestTransferProgressBounds(t *testing.T) {
	for _, tc := range []struct {
		name, body   string
		ok, terminal bool
	}{
		{"repeat", `{"done":5}`, true, true},
		{"complete", `{"done":10}`, true, true},
		{"complete-without-ack", `{"done":10}`, false, false},
		{"decrease", `{"done":4}`, false, true},
		{"oversize", `{"done":11}`, false, true},
		{"null", `{"done":null}`, false, true},
		{"alias", `{"Done":8}`, false, true},
		{"unknown", `{"done":8,"bytes":8}`, false, true},
		{"duplicate", `{"done":6,"done":8}`, false, true},
		{"fraction", `{"done":7.5}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, gate := net.Pipe()
			defer client.Close()
			go func() {
				defer gate.Close()
				for _, body := range []string{`{"done":0}`, `{"done":5}`, tc.body} {
					if transferFrame(gate, "progress", json.RawMessage(body)) != nil {
						return
					}
				}
				if tc.terminal {
					_ = transferFrame(gate, "ok", struct{}{})
				}
			}()
			var seen []int64
			err := receiveTransfer(client, "ok", &struct{}{}, 10, func(n int64) { seen = append(seen, n) })
			want := []int64{0, 5}
			if tc.name == "repeat" {
				want = append(want, 5)
			} else if tc.name == "complete" || !tc.terminal {
				want = append(want, 10)
			}
			if (err == nil) != tc.ok || !slices.Equal(seen, want) || !tc.terminal && !lostDataLane(err) {
				t.Fatal(seen, err)
			}
		})
	}
}

func TestTransferHeaderRequiresIndexAndNegotiation(t *testing.T) {
	plan, e := makeBlockPlan(4, 4, nil)
	if e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(t.TempDir(), "x")
	if e = os.WriteFile(file, []byte("four"), 0600); e != nil {
		t.Fatal(e)
	}
	f, e := os.Open(file)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	for _, ack := range []any{struct{}{}, map[string]int{"i": 1}} {
		a, p := net.Pipe()
		go func() {
			defer p.Close()
			_, _ = proto.ReadMsg(p)
			_, _ = io.CopyN(io.Discard, p, 4)
			_ = transferFrame(p, "ok", ack)
		}()
		if _, e = plan.upload(a, f, 0); e == nil {
			t.Fatal("accepted bad ack", ack)
		}
		a.Close()
	}
	for _, hdr := range []any{
		map[string]any{"sha256": digestBytes([]byte("four"))},
		map[string]any{"i": 0, "sha256": digestBytes([]byte("four")), "n": 0},
		map[string]any{"i": 0, "sha256": digestBytes([]byte("four")), "z": "zlib", "n": 2},
	} {
		a, p := net.Pipe()
		go func() { defer p.Close(); _, _ = proto.ReadMsg(p); _ = transferFrame(p, "chunk", hdr) }()
		if _, _, e = plan.download(a, 0); e == nil || lostDataLane(e) {
			t.Fatal("accepted bad chunk header", hdr, e)
		}
		a.Close()
	}
}

func TestTransferPlanAndProgress(t *testing.T) {
	for _, v := range []struct {
		n int64
		k int
	}{{0, 1}, {1, 0}, {1, station.ChunkSize + 1}, {pcMaxFile + 1, station.ChunkSize}, {maxTransferBlocks + 1, 1}} {
		if _, e := makeBlockPlan(v.n, v.k, nil); e == nil {
			t.Fatal(v)
		}
	}
	plan, e := makeBlockPlan(2304, 1024, []string{"zlib"})
	if e != nil || !plan.compress || plan.length(2) != 256 || plan.length(3) != 0 {
		t.Fatal(plan, e)
	}
	missing, prog := plan.pending("取", []bool{true, false, false})
	if !slices.Equal(missing, []int{1, 2}) || prog.start != 1024 {
		t.Fatal(missing, prog)
	}
	prog.add(1024, 512)
	prog.add(256, 256)
	text := prog.summary(prog.since.Add(time.Second))
	if !strings.Contains(text, "1.2 KB") || !strings.Contains(text, "768 B") || !strings.Contains(text, "1.0 秒") {
		t.Fatal(text)
	}
	prog.wire = 1216
	if strings.Contains(prog.summary(prog.since.Add(time.Second)), "压缩") {
		t.Fatal("reported savings at 95 percent")
	}
}
