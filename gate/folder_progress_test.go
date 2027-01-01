package gate

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

func TestFolderCheckDeadlines(t *testing.T) {
	for _, v := range []struct {
		op   string
		long bool
	}{{"sum", true}, {"commit", true}, {"read", false}, {"write", false}, {"release", false}, {"unknown", false}} {
		m, _ := proto.NewMsg("fixture.folder", 0, station.FileSlice{Op: v.op, Xfer: "id"})
		d := 30 * time.Second
		if v.long {
			d = 1805 * time.Second
		}
		if requestTimeout(m) != d {
			t.Fatal(v, requestTimeout(m))
		}
	}
	for _, n := range []int64{station.InlineBytes, station.InlineBytes + 1, 8 << 30, (65536 << 30) + 1} {
		m, _ := proto.NewMsg("put", 0, proto.PutReq{Path: "素材/x", Size: n, Xfer: "id"})
		d := 30 * time.Second
		if n > station.InlineBytes && n <= 65536<<30 {
			d = 1805 * time.Second
		}
		if requestTimeout(m) != d {
			t.Fatal(n, requestTimeout(m))
		}
	}
	m, _ := proto.NewMsg("fixture.folder", 0, map[string]any{"op": "commit", "xfer": "id", "data": "YQ=="})
	if requestTimeout(m) != 30*time.Second {
		t.Fatal("data frame accepted as commit")
	}
}

func TestFolderProgressDoesNotConsumeFinalReply(t *testing.T) {
	a, b := net.Pipe()
	s := proto.NewSession(a, proto.Negotiated{}, time.Hour, 15*time.Second)
	defer s.Close()
	defer b.Close()
	g := &Gate{sess: s}
	go g.stationLoop()
	b.SetDeadline(time.Now().Add(10 * time.Second))
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	values := make(chan int64, 8)
	hold := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		request, _ := proto.NewMsg("fixture.folder", 88, station.FileSlice{Xfer: "token", Op: "sum"})
		reply, e := g.forwardWithProgress(ctx, request, func(n int64) error {
			values <- n
			select {
			case <-hold:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		if e == nil && (reply.ID != 88 || reply.T != "reply") {
			e = errors.New("missing final reply")
		}
		done <- e
	}()
	wire, e := proto.ReadMsg(b)
	if e != nil || wire.ID == 0 {
		t.Fatal(wire, e)
	}
	send := func(id uint64, n int64, kind string) {
		frame, _ := proto.NewMsg(kind, id, proto.Progress{Done: n})
		if e := proto.WriteMsg(b, frame); e != nil {
			t.Fatal(e)
		}
	}
	send(wire.ID+1, 9999, "progress")
	send(wire.ID, 1, "progress")
	select {
	case got := <-values:
		if got != 1 {
			t.Fatal(got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// A blocked PC reader cannot block the station loop or take the
	// reserved final-response buffer away from this request.
	for i := 2; i < 27; i++ {
		send(wire.ID, int64(i), "progress")
	}
	send(wire.ID, 27, "reply")
	send(wire.ID, 28, "progress")
	close(hold)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if len(values) != 1 || <-values != 2 {
		t.Fatal("progress not coalesced")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.pending) != 0 {
		t.Fatal("request leaked")
	}
}

func TestLocalFolderExchangeConsumesProgress(t *testing.T) {
	for _, n := range []int64{7, -1} {
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			_, _ = proto.ReadMsg(b)
			m, _ := proto.NewMsg("progress", 0, proto.Progress{Done: n})
			if proto.WriteMsg(b, m) == nil {
				ok, _ := proto.NewMsg("ok", 0, struct{}{})
				_ = proto.WriteMsg(b, ok)
			}
		}()
		got, e := localFolderExchange(t.Context(), a, "commit", struct{}{}, nil, "ok")
		a.Close()
		if n >= 0 && (e != nil || got.T != "ok") || n < 0 && e == nil {
			t.Fatal(got, e)
		}
	}
}
