package mux

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func sessionPair(t *testing.T) (*Session, *Session) {
	t.Helper()
	a, b := net.Pipe()
	x, y := New(a, Config{Initiator: true}), New(b, Config{})
	t.Cleanup(func() { x.Close(); y.Close() })
	return x, y
}

type openResult struct {
	stream *Stream
	err    error
}

func beginOpen(ctx context.Context, s *Session, target string) <-chan openResult {
	ready := make(chan openResult, 1)
	go func() { st, e := s.Open(ctx, target); ready <- openResult{st, e} }()
	return ready
}
func startStream(t *testing.T, s, r *Session, target string) (*Stream, *Stream) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := beginOpen(ctx, s, target)
	in, err := r.Accept(ctx)
	if err != nil || in == nil || in.Target() != target {
		t.Fatal(target, in, err)
	}
	if err = in.Confirm(); err != nil {
		t.Fatal(target, err)
	}
	select {
	case call := <-result:
		if call.err != nil || call.stream == nil || call.stream.ID() != in.ID() {
			t.Fatal(call)
		}
		return call.stream, in
	case <-ctx.Done():
		t.Fatal(target, ctx.Err())
	}
	return nil, nil
}
func checkNoUserStreams(t *testing.T, s *Session) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.localOpen != 0 || s.peerOpen != 0 || len(s.streams) > 1 || len(s.streams) == 1 && s.streams[0] != s.ctrl {
		t.Fatalf("live stream leak local=%d peer=%d total=%d", s.localOpen, s.peerOpen, len(s.streams))
	}
}

func TestMuxExhaustWindowAndResume(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, r := sessionPair(t)
		out, in := startStream(t, s, r, "bulk")
		payload := bytes.Repeat([]byte("0123456789abcdef"), (initialWindow*3)/16+7)
		done := make(chan error, 1)
		go func() {
			n, err := out.Write(payload)
			if err == nil && n != len(payload) {
				err = io.ErrShortWrite
			}
			if err == nil {
				err = out.CloseWrite()
			}
			done <- err
		}()
		synctest.Wait()
		select {
		case e := <-done:
			t.Fatalf("window was bypassed: %v", e)
		default:
		}
		s.mu.Lock()
		credit := out.sendWindow
		s.mu.Unlock()
		r.mu.Lock()
		buffered := len(in.buf)
		r.mu.Unlock()
		if credit != 0 || buffered != initialWindow {
			t.Fatalf("credit=%d buffered=%d", credit, buffered)
		}
		got, e := io.ReadAll(in)
		if e != nil || !bytes.Equal(payload, got) {
			t.Fatalf("size=%d err=%v", len(got), e)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if n, e := out.Write([]byte("late")); n != 0 || !errors.Is(e, io.ErrClosedPipe) {
			t.Fatal(n, e)
		}
		if _, e = in.Write([]byte("ack")); e != nil {
			t.Fatal(e)
		}
		if e = in.CloseWrite(); e != nil {
			t.Fatal(e)
		}
		ack, e := io.ReadAll(out)
		if string(ack) != "ack" || e != nil {
			t.Fatal(string(ack), e)
		}
		checkNoUserStreams(t, s)
		checkNoUserStreams(t, r)
	})
}

func TestMuxFullDuplexManyIDs(t *testing.T) {
	a, b := sessionPair(t)
	var wg sync.WaitGroup
	const count = 8
	errs := make(chan error, count*4+4)
	exchange := func(sender, receiver *Stream, n int) {
		data := bytes.Repeat([]byte(fmt.Sprintf("[%02d]", n)), initialWindow/4+int(sender.ID())*457)
		wg.Add(2)
		go func() {
			defer wg.Done()
			k, e := sender.Write(data)
			if e == nil && k != len(data) {
				e = io.ErrShortWrite
			}
			if e == nil {
				e = sender.CloseWrite()
			}
			if e != nil {
				errs <- fmt.Errorf("%d write: %w", n, e)
			}
		}()
		go func() {
			defer wg.Done()
			p, e := io.ReadAll(receiver)
			if e != nil || !bytes.Equal(p, data) {
				errs <- fmt.Errorf("%d read %d/%d: %v", n, len(p), len(data), e)
			}
		}()
	}
	for i := 1; i <= count; i++ {
		left, right := a, b
		if i%2 == 0 {
			left, right = b, a
		}
		x, y := startStream(t, left, right, fmt.Sprintf("fixture/%d", i))
		if x.ID() != uint32(i) {
			t.Fatal("stream parity", x.ID(), i)
		}
		exchange(x, y, i)
		exchange(y, x, -i)
	}
	exchange(a.Control(), b.Control(), 0)
	exchange(b.Control(), a.Control(), 100)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(12 * time.Second):
		t.Fatal("duplex deadlock")
	}
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	checkNoUserStreams(t, a)
	checkNoUserStreams(t, b)
}

func TestMuxRefusedAndCancelledOpen(t *testing.T) {
	a, b := sessionPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	refused := beginOpen(ctx, a, "拒绝")
	in, e := b.Accept(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if e = in.Refuse("busy"); e != nil {
		t.Fatal(e)
	}
	res := <-refused
	var why *RefusedError
	if res.stream != nil || !errors.As(res.err, &why) || why.Reason != "busy" {
		t.Fatal(res)
	}
	if !errors.Is(in.Confirm(), io.ErrClosedPipe) {
		t.Fatal("already refused")
	}
	waiting, stop := context.WithCancel(ctx)
	pending := beginOpen(waiting, a, "cancel")
	in, e = b.Accept(ctx)
	if e != nil {
		t.Fatal(e)
	}
	stop()
	select {
	case res = <-pending:
		if !errors.Is(res.err, context.Canceled) {
			t.Fatal(res)
		}
	case <-ctx.Done():
		t.Fatal("pending open stuck")
	}
	select {
	case <-in.resetDone:
	case <-ctx.Done():
		t.Fatal("RESET not delivered")
	}
	checkNoUserStreams(t, a)
	checkNoUserStreams(t, b)
}

func TestMuxBlockedIOAndClose(t *testing.T) {
	for _, mode := range []string{"local-reset", "remote-reset", "session-close"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, b := sessionPair(t)
				x, y := startStream(t, a, b, "test")
				read, write := make(chan error, 1), make(chan error, 1)
				go func() { _, e := x.Read(make([]byte, 1)); read <- e }()
				go func() {
					n, e := x.Write(make([]byte, initialWindow+1))
					if n != initialWindow {
						t.Errorf("blocked write count %d", n)
					}
					write <- e
				}()
				synctest.Wait()
				if len(read)+len(write) != 0 {
					t.Fatal("expected both calls to block")
				}
				switch mode {
				case "local-reset":
					x.Close()
				case "remote-reset":
					y.Close()
				case "session-close":
					a.Close()
				}
				synctest.Wait()
				for _, q := range []chan error{read, write} {
					select {
					case e := <-q:
						if e == nil || mode != "session-close" && !errors.Is(e, io.ErrClosedPipe) {
							t.Fatal(e)
						}
					default:
						t.Fatal("I/O not released")
					}
				}
				checkNoUserStreams(t, a)
				checkNoUserStreams(t, b)
			})
		})
	}
}

func TestMuxProtocolViolations(t *testing.T) {
	open := Frame{Kind: Open, Stream: 1}
	invalid := map[string][]Frame{
		"wrong parity":          {{Kind: Open, Stream: 2}},
		"invalid ID":            {{Kind: Open, Stream: 1<<31 | 1}},
		"reused ID":             {open, open},
		"before confirmation":   {open, {Kind: Data, Stream: 1, Data: []byte("oops")}},
		"future stream":         {{Kind: Reset, Stream: 3}},
		"credit overflow":       {{Kind: Window, Data: binary.BigEndian.AppendUint32(nil, maxCredit)}},
		"after FIN":             {{Kind: Fin}, {Kind: Data, Data: []byte("oops")}},
		"remote accepts itself": {open, {Kind: Accepted, Stream: 1}},
	}
	for i := 0; i <= initialWindow/MaxFrame; i++ {
		invalid["receive window"] = append(invalid["receive window"], Frame{Kind: Data, Data: make([]byte, MaxFrame)})
	}
	for name, seq := range invalid {
		t.Run(name, func(t *testing.T) {
			a, peer := net.Pipe()
			defer peer.Close()
			peer.SetDeadline(time.Now().Add(3 * time.Second))
			s := New(a, Config{})
			defer s.Close()
			for _, f := range seq {
				if e := WriteFrame(peer, f); e != nil {
					t.Fatal(e)
				}
			}
			select {
			case <-s.Done():
			case <-time.After(3 * time.Second):
				t.Fatal("protocol error ignored")
			}
			if !errors.Is(s.Err(), ErrProtocol) {
				t.Fatal(s.Err())
			}
		})
	}
}

func TestMuxDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, p := net.Pipe()
		defer p.Close()
		s := New(a, Config{ReadTimeout: 5 * time.Second})
		defer s.Close()
		time.Sleep(4 * time.Second)
		if err := WriteFrame(p, Frame{Kind: Data, Data: []byte("alive")}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(4 * time.Second)
		if s.Err() != nil {
			t.Fatal("early timeout")
		}
		time.Sleep(2 * time.Second)
		if !errors.Is(s.Err(), context.DeadlineExceeded) {
			t.Fatal(s.Err())
		}
	})
	synctest.Test(t, func(t *testing.T) {
		a, p := net.Pipe()
		defer p.Close()
		s := New(a, Config{WriteTimeout: 5 * time.Second})
		defer s.Close()
		start := time.Now()
		_, e := s.Control().Write([]byte("blocked"))
		if e == nil || !errors.Is(s.Err(), context.DeadlineExceeded) || time.Since(start) != 5*time.Second {
			t.Fatal(e, s.Err(), time.Since(start))
		}
	})
}

func TestMuxCancelledOpensDoNotFillQueue(t *testing.T) {
	a, peer := net.Pipe()
	defer peer.Close()
	s := New(a, Config{})
	defer s.Close()
	for i := 0; i <= maxStreams; i++ {
		id := uint32(i*2 + 1)
		if e := s.handle(Frame{Kind: Open, Stream: id}); e != nil {
			t.Fatal("open", i, e)
		}
		if e := s.handle(Frame{Kind: Reset, Stream: id}); e != nil {
			t.Fatal("reset", i, e)
		}
	}
	checkNoUserStreams(t, s)
}

func TestMuxSimultaneousOpenBothDirections(t *testing.T) {
	a, b := sessionPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	type opened struct {
		target string
		result <-chan openResult
	}
	const count = 20
	calls := make([]opened, 0, count*2)
	for i := 0; i < count; i++ {
		for side, s := range []*Session{a, b} {
			target := fmt.Sprintf("fixed-%d-%d", side, i)
			calls = append(calls, opened{target, beginOpen(ctx, s, target)})
		}
	}
	// Either end may initiate. Confirmation order can differ from OPEN order.
	accepted := map[string]*Stream{}
	for i := 0; i < count; i++ {
		for side, s := range []*Session{b, a} {
			stream, e := s.Accept(ctx)
			if e != nil {
				t.Fatal(e)
			}
			if stream.ID() != uint32(2*i+1+side) {
				t.Fatal("non-monotone OPEN", i, side, stream.ID())
			}
			if accepted[stream.Target()] != nil {
				t.Fatal("duplicate target", stream.Target())
			}
			accepted[stream.Target()] = stream
		}
	}
	for i := len(calls) - 1; i >= 0; i-- {
		c := calls[i]
		peer := accepted[c.target]
		if peer == nil {
			t.Fatal("missing", c.target)
		}
		if e := peer.Confirm(); e != nil {
			t.Fatal(e)
		}
	}
	for _, c := range calls {
		select {
		case r := <-c.result:
			if r.err != nil || r.stream == nil || r.stream.Target() != c.target || r.stream.ID() != accepted[c.target].ID() {
				t.Fatal(c.target, r.err)
			}
			if e := r.stream.Close(); e != nil {
				t.Fatal(e)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	for _, stream := range accepted {
		select {
		case <-stream.resetDone:
		case <-ctx.Done():
			t.Fatal("missing reset", stream.ID())
		}
	}
	checkNoUserStreams(t, a)
	checkNoUserStreams(t, b)
}

func TestMuxOpenLimitAndQueueOrder(t *testing.T) {
	a, peer := net.Pipe()
	defer peer.Close()
	s := New(a, Config{})
	defer s.Close()
	for i := 0; i < maxStreams; i++ {
		if e := s.handle(Frame{Kind: Open, Stream: uint32(2*i + 1)}); e != nil {
			t.Fatal(i, e)
		}
	}
	last := uint32(2*maxStreams + 1)
	if e := s.handle(Frame{Kind: Open, Stream: last}); !errors.Is(e, ErrProtocol) {
		t.Fatal("active stream limit", e)
	}
	middle := uint32(2*(maxStreams/2) + 1)
	if e := s.handle(Frame{Kind: Reset, Stream: middle}); e != nil {
		t.Fatal("failed reset", e)
	}
	if e := s.handle(Frame{Kind: Open, Stream: last}); e != nil {
		t.Fatal("failed to reuse released capacity", e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	for id := uint32(1); id <= last; id += 2 {
		if id == middle {
			continue
		}
		in, e := s.Accept(ctx)
		if e != nil || in.ID() != id {
			t.Fatal("accept order", id, in, e)
		}
		if e = s.handle(Frame{Kind: Reset, Stream: id}); e != nil {
			t.Fatal(e)
		}
	}
	checkNoUserStreams(t, s)
}

func TestMuxClosePendingAcceptAndOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := sessionPair(t)
		result := beginOpen(t.Context(), a, "queued")
		synctest.Wait()
		if e := b.Close(); e != nil {
			t.Fatal(e)
		}
		synctest.Wait()
		if st, e := b.Accept(t.Context()); st != nil || e == nil {
			t.Fatal("closed session delivered queued request")
		}
		select {
		case req := <-result:
			if req.err == nil {
				t.Fatal("closed open succeeded")
			}
		default:
			t.Fatal("blocked open")
		}
		checkNoUserStreams(t, a)
		checkNoUserStreams(t, b)
	})
}

func TestMuxCancelWhilePeerNotReading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		defer b.Close()
		s := New(a, Config{Initiator: true})
		ctx, cancel := context.WithCancel(t.Context())
		pending := beginOpen(ctx, s, "pending")
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case r := <-pending:
			if !errors.Is(r.err, context.Canceled) {
				t.Fatal(r.err)
			}
		default:
			t.Fatal("open call blocked on unread pipe")
		}
		s.Close()
		synctest.Wait()
		checkNoUserStreams(t, s)
	})
}

func TestMuxFinishedBytesSurvivePeerEOF(t *testing.T) {
	a, b := sessionPair(t)
	x, y := startStream(t, a, b, "finished")
	const payload = "final block"
	if _, e := x.Write([]byte(payload)); e != nil {
		t.Fatal(e)
	}
	if e := x.CloseWrite(); e != nil {
		t.Fatal(e)
	}
	if e := a.Close(); e != nil {
		t.Fatal(e)
	}
	select {
	case <-b.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("peer EOF not observed")
	}
	// A FIN received before EOF represents a completed byte stream. Its
	// payload belongs to the reader even if the session has already ended.
	got, e := io.ReadAll(y)
	if e != nil || string(got) != payload {
		t.Fatalf("drain after FIN: %q (%v), session %v", got, e, b.Err())
	}
	checkNoUserStreams(t, b)
}
