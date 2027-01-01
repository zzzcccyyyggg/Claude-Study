package mux

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

type relayPipe struct{ net.Conn }

func (r relayPipe) CloseWrite() error { return nil }

func TestRelayCopiesBothDirections(t *testing.T) {
	a, aPeer := net.Pipe()
	b, bPeer := net.Pipe()
	defer aPeer.Close()
	defer bPeer.Close()
	done := make(chan error, 1)
	go func() { done <- Relay(context.Background(), relayPipe{a}, relayPipe{b}, 0) }()
	go func() { _, _ = aPeer.Write([]byte("to-b")) }()
	buf := make([]byte, 4)
	if _, err := io.ReadFull(bPeer, buf); err != nil || string(buf) != "to-b" {
		t.Fatalf("a to b = %q, %v", buf, err)
	}
	go func() { _, _ = bPeer.Write([]byte("to-a")) }()
	if _, err := io.ReadFull(aPeer, buf); err != nil || string(buf) != "to-a" {
		t.Fatalf("b to a = %q, %v", buf, err)
	}
	_ = aPeer.Close()
	_ = bPeer.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("relay did not stop")
	}
}

func TestRelayContextCancellation(t *testing.T) {
	a, _ := net.Pipe()
	b, _ := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Relay(ctx, relayPipe{a}, relayPipe{b}, 0) }()
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("relay did not stop after cancellation")
	}
}

type scriptedRelayStream struct {
	read      chan []byte
	writes    chan []byte
	closed    chan struct{}
	closeOnce sync.Once
	writeOnce sync.Once
}

func newScriptedRelayStream() *scriptedRelayStream {
	return &scriptedRelayStream{read: make(chan []byte, 8), writes: make(chan []byte, 8), closed: make(chan struct{})}
}
func (s *scriptedRelayStream) Read(p []byte) (int, error) {
	select {
	case <-s.closed:
		return 0, io.ErrClosedPipe
	case data := <-s.read:
		if data == nil {
			return 0, io.EOF
		}
		n := copy(p, data)
		return n, nil
	}
}
func (s *scriptedRelayStream) Write(p []byte) (int, error) {
	data := append([]byte(nil), p...)
	select {
	case <-s.closed:
		return 0, io.ErrClosedPipe
	case s.writes <- data:
		return len(p), nil
	}
}
func (s *scriptedRelayStream) CloseWrite() error {
	s.writeOnce.Do(func() {})
	return nil
}
func (s *scriptedRelayStream) Close() error {
	s.closeOnce.Do(func() { close(s.closed) })
	return nil
}

func TestRelayCleanHalfCloseKeepsReverseDirection(t *testing.T) {
	a, b := newScriptedRelayStream(), newScriptedRelayStream()
	done := make(chan error, 1)
	go func() { done <- Relay(context.Background(), a, b, 0) }()
	a.read <- []byte("request")
	a.read <- nil
	select {
	case got := <-b.writes:
		if string(got) != "request" {
			t.Fatalf("request=%q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("request was not relayed")
	}
	b.read <- []byte("response")
	b.read <- nil
	select {
	case got := <-a.writes:
		if string(got) != "response" {
			t.Fatalf("response=%q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("response was not relayed")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("relay did not finish after two clean half-closes")
	}
}

type failingRelayStream struct {
	err    error
	block  bool
	closed chan struct{}
	once   sync.Once
}

func (s *failingRelayStream) Read([]byte) (int, error) {
	if s.block {
		<-s.closed
	}
	return 0, s.err
}
func (s *failingRelayStream) Write([]byte) (int, error) {
	<-s.closed
	return 0, io.ErrClosedPipe
}
func (s *failingRelayStream) CloseWrite() error { return nil }
func (s *failingRelayStream) Close() error {
	s.once.Do(func() { close(s.closed) })
	return nil
}

func TestRelayCopyErrorClosesReverseBlockedCopy(t *testing.T) {
	want := errors.New("source failed")
	a := &failingRelayStream{err: want, closed: make(chan struct{})}
	b := &failingRelayStream{err: io.ErrClosedPipe, block: true, closed: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- Relay(context.Background(), a, b, 0) }()
	select {
	case err := <-done:
		if !errors.Is(err, want) {
			t.Fatalf("error=%v want=%v", err, want)
		}
	case <-time.After(time.Second):
		t.Fatal("reverse copy remained blocked after source failure")
	}
}

func TestRelayCancellationBeforeStartDoesNotCloseStreams(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a, b := newScriptedRelayStream(), newScriptedRelayStream()
	if err := Relay(ctx, a, b, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v", err)
	}
	select {
	case <-a.closed:
		t.Fatal("cancelled-before-start closed source")
	default:
	}
	select {
	case <-b.closed:
		t.Fatal("cancelled-before-start closed destination")
	default:
	}
}

func TestRelayIdleTimeoutResetsOnActivity(t *testing.T) {
	a, b := newScriptedRelayStream(), newScriptedRelayStream()
	done := make(chan error, 1)
	const idle = 60 * time.Millisecond
	go func() { done <- Relay(context.Background(), a, b, idle) }()
	for i := 0; i < 2; i++ {
		a.read <- []byte("x")
		select {
		case <-b.writes:
		case <-time.After(time.Second):
			t.Fatal("activity was not relayed")
		}
		time.Sleep(idle / 3)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error=%v", err)
		}
	case <-time.After(idle * 3):
		t.Fatal("idle timeout did not close relay")
	}
}
