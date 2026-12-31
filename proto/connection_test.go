package proto

import (
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

func TestHandshakeAndHeartbeat(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	other := make(chan error, 1)
	go func() {
		_, e := Handshake(right, Hello{Role: "station", Min: 1, Max: 3, Caps: []string{"a", "b"}}, time.Second)
		other <- e
	}()
	n, e := Handshake(left, Hello{Role: "gate", Min: 2, Max: 4, Caps: []string{"b"}}, time.Second)
	if e != nil || <-other != nil || n.Version != 3 || len(n.Caps) != 1 || n.Caps[0] != "b" {
		t.Fatal(n, e)
	}
	s := NewSession(left, n, time.Hour, time.Second)
	defer s.Close()
	go func() {
		req, e := ReadMsg(right)
		if e != nil || req.T != "ping" {
			other <- errors.New("missing ping")
			return
		}
		// Leave a measurable round trip on low resolution Windows clocks.
		time.Sleep(20 * time.Millisecond)
		for _, kind := range []string{"pong", "ping"} {
			if e = WriteMsg(right, Msg{T: kind}); e != nil {
				other <- e
				return
			}
		}
		req, e = ReadMsg(right)
		if e != nil || req.T != "pong" {
			other <- errors.New("missing pong")
			return
		}
		other <- WriteMsg(right, Msg{T: "reply", ID: 7})
	}()
	s.Probe()
	m, e := s.Recv()
	if e != nil || m.ID != 7 || <-other != nil || s.probeAt.Load() != 0 || s.RTT() <= 0 {
		t.Fatal(m, e, s.probeAt.Load(), s.RTT())
	}
}
func TestDeadlineAndProbe(t *testing.T) {
	left, right := net.Pipe()
	defer right.Close()
	s := NewSession(left, Negotiated{}, time.Hour, 200*time.Millisecond)
	defer s.Close()
	s.lastRecv.Store(time.Now().Add(-time.Millisecond).UnixNano())
	s.Probe()
	if req, err := ReadMsg(right); err != nil || req.T != "ping" {
		t.Fatal(req, err)
	}
	select {
	case <-s.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("watchdog")
	}
	if _, err := s.Recv(); !errors.Is(err, ErrSilent) {
		t.Fatal(err)
	}
	if err := s.Send(Msg{T: "x"}); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
}
func TestHandshakeRejectsWrongMessage(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() { ReadMsg(b); WriteMsg(b, Msg{T: "oops"}) }()
	_, err := Handshake(a, Hello{Role: "gate", Min: 1, Max: 1}, time.Second)
	if !errors.Is(err, ErrProtocol) {
		t.Fatal(err)
	}
}

func TestHandshakeRejectsNonzeroHelloID(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() {
		if _, err := ReadMsg(b); err == nil {
			_ = WriteMsg(b, Msg{T: "hello", ID: 1, Body: []byte(`{"role":"station","min":1,"max":1}`)})
		}
	}()
	_, err := Handshake(a, Hello{Role: "gate", Min: 1, Max: 1}, time.Second)
	if !errors.Is(err, ErrProtocol) {
		t.Fatal(err)
	}
}

func TestHandshakeRejectsMalformedPeerHello(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() {
		if _, err := ReadMsg(b); err == nil {
			_ = WriteMsg(b, Msg{T: "hello", Body: []byte(`{"role":"station","min":3,"max":1}`)})
		}
	}()
	_, err := Handshake(a, Hello{Role: "gate", Min: 1, Max: 1}, time.Second)
	if !errors.Is(err, ErrProtocol) {
		t.Fatal(err)
	}
}

func TestHandshakeRejectsMalformedLocalHelloBeforeWrite(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if _, err := Handshake(a, Hello{Role: "gate", Min: 2, Max: 1}, time.Second); !errors.Is(err, ErrProtocol) {
		t.Fatal(err)
	}
	if err := b.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadMsg(b); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("malformed local hello was written: %v", err)
	}
}
