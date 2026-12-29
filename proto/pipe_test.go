package proto

import (
	"net"
	"testing"
	"time"
)

// Each endpoint must keep reading while the other replies to a ping.
// With synchronous replies both readers would instead wait in Write.
func TestPipeConcurrentHeartbeat(t *testing.T) {
	a, b := net.Pipe()
	x, y := NewSession(a, Negotiated{}, time.Hour, 2*time.Second), NewSession(b, Negotiated{}, time.Hour, 2*time.Second)
	defer x.Close()
	defer y.Close()
	type result struct {
		m   Msg
		err error
	}
	recv := make(chan result, 2)
	sent := make(chan error, 2)
	for _, s := range []*Session{x, y} {
		go func() { sent <- s.ping() }()
		go func() { m, e := s.Recv(); recv <- result{m, e} }()
	}
	for range 2 {
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(time.Second)
	// A same-tick RTT can legitimately round down to zero on Windows.
	pending := func(s *Session) bool {
		s.rmu.Lock()
		defer s.rmu.Unlock()
		return len(s.pings) != 0
	}
	for pending(x) || pending(y) {
		if time.Now().After(deadline) {
			t.Fatalf("stalled heartbeat replies: %v %v", x.RTT(), y.RTT())
		}
		time.Sleep(time.Millisecond)
	}
	for _, s := range []*Session{x, y} {
		go func() { sent <- s.Send(Msg{T: "reply", ID: 5}) }()
	}
	for range 2 {
		if e := <-sent; e != nil {
			t.Fatal(e)
		}
		if r := <-recv; r.err != nil || r.m.T != "reply" || r.m.ID != 5 {
			t.Fatal(r)
		}
	}
}
