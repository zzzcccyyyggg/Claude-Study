package proto

import (
	"errors"
	"fmt"
	"net"
	"time"
)

var ErrSilent = errors.New("peer silent")

// Handshake exchanges a protocol hello over an already supplied connection.
// This exchange negotiates versions and capabilities. It does not establish identity.
func Handshake(c net.Conn, local Hello, timeout time.Duration) (Negotiated, error) {
	if err := validateHello(local); err != nil {
		return Negotiated{}, fmt.Errorf("%w: %v", ErrProtocol, err)
	}
	if timeout > 0 {
		if err := c.SetDeadline(time.Now().Add(timeout)); err != nil {
			return Negotiated{}, err
		}
		defer c.SetDeadline(time.Time{})
	}
	m, err := NewMsg("hello", 0, local)
	if err != nil {
		return Negotiated{}, err
	}
	sent := make(chan error, 1)
	go func() {
		err := WriteMsg(c, m)
		if err != nil {
			c.Close()
		}
		sent <- err
	}()
	hello, readErr := ReadMsg(c)
	if readErr != nil {
		c.Close()
	}
	writeErr := <-sent
	if readErr != nil {
		return Negotiated{}, readErr
	}
	if writeErr != nil {
		return Negotiated{}, writeErr
	}
	if hello.T != "hello" {
		return Negotiated{}, fmt.Errorf("%w: expected hello", ErrProtocol)
	}
	if hello.ID != 0 {
		return Negotiated{}, fmt.Errorf("%w: hello id must be zero", ErrProtocol)
	}
	var peer Hello
	if err = hello.Decode(&peer); err != nil {
		return Negotiated{}, fmt.Errorf("%w: %v", ErrProtocol, err)
	}
	n, err := Negotiate(local, peer)
	if err != nil {
		return Negotiated{}, fmt.Errorf("%w: %v", ErrProtocol, err)
	}
	return n, nil
}

// NewSession starts the two timers visible in proto/session.go. Recv must
// have one consumer, while Send may be called by multiple goroutines.
// net.Pipe has no socket send buffer. If both peers receive a ping
// together, replying synchronously in both readers deadlocks the pipe.
// Hand responses to the existing heartbeat writer, with one bounded
// queue per connection. Keep Session's recovered field layout unchanged.
type pipeHeartbeat struct {
	net.Conn
	pongs chan struct{}
}

func NewSession(c net.Conn, n Negotiated, pingEvery, timeout time.Duration) *Session {
	if pingEvery <= 0 {
		pingEvery = 5 * time.Second
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	if addr := c.LocalAddr(); addr != nil && addr.Network() == "pipe" {
		c = &pipeHeartbeat{Conn: c, pongs: make(chan struct{}, 8)}
	}
	s := &Session{c: c, Version: n.Version, Peer: n.Peer, Caps: n.Caps, pingEvery: pingEvery, timeout: timeout, closed: make(chan struct{})}
	s.lastRecv.Store(time.Now().UnixNano())
	go s.pinger()
	go s.watchdog()
	return s
}

func (s *Session) Close() error {
	var err error
	s.once.Do(func() { close(s.closed); err = s.c.Close() })
	return err
}
func (s *Session) Done() <-chan struct{} { return s.closed }

func (s *Session) Send(m Msg) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	select {
	case <-s.closed:
		return net.ErrClosed
	default:
	}
	if err := s.c.SetWriteDeadline(time.Now().Add(s.timeout)); err != nil {
		return err
	}
	return WriteMsg(s.c, m)
}

func (a activity) Read(b []byte) (int, error) {
	n, err := a.s.c.Read(b)
	if n > 0 {
		now := time.Now().UnixNano()
		a.s.lastRecv.Store(now)
		if p := a.s.probeAt.Load(); p != 0 && p <= now {
			a.s.probeAt.CompareAndSwap(p, 0)
		}
	}
	return n, err
}

func (s *Session) Recv() (Msg, error) {
	for {
		m, err := ReadMsg(activity{s: s})
		if err != nil {
			if s.silent.Load() {
				return Msg{}, ErrSilent
			}
			return Msg{}, err
		}
		switch m.T {
		case "ping":
			if p, ok := s.c.(*pipeHeartbeat); ok {
				select {
				case p.pongs <- struct{}{}:
					continue
				case <-s.closed:
					return Msg{}, net.ErrClosed
				}
			}
			if err = s.Send(Msg{T: "pong"}); err != nil {
				return Msg{}, err
			}
		case "pong":
			s.gotPong(time.Now())
		default:
			return m, nil
		}
	}
}

func (s *Session) ping() error {
	s.rmu.Lock()
	if len(s.pings) < 8 {
		s.pings = append(s.pings, time.Now())
	}
	s.rmu.Unlock()
	return s.Send(Msg{T: "ping"})
}
func (s *Session) pinger() {
	var pongs <-chan struct{}
	if p, ok := s.c.(*pipeHeartbeat); ok {
		pongs = p.pongs
	}
	tick := time.NewTicker(s.pingEvery)
	defer tick.Stop()
	for {
		select {
		case <-s.closed:
			return
		case <-pongs:
			if s.Send(Msg{T: "pong"}) != nil {
				s.Close()
				return
			}
		case <-tick.C:
			if s.ping() != nil {
				s.Close()
				return
			}
		}
	}
}
func (s *Session) Probe() {
	if s.probeAt.CompareAndSwap(0, time.Now().UnixNano()) {
		// Probe.func1 only issues a ping. The watchdog owns expiry.
		go s.ping()
	}
}
func (s *Session) stale(now time.Time) bool {
	last, p := s.lastRecv.Load(), s.probeAt.Load()
	return now.UnixNano()-last > int64(s.timeout) || (p > last && now.UnixNano()-p > int64(s.timeout/2))
}
func (s *Session) watchdog() {
	tick := time.NewTicker(max(time.Millisecond, min(s.timeout/20, time.Second)))
	defer tick.Stop()
	for {
		select {
		case <-s.closed:
			return
		case now := <-tick.C:
			if s.stale(now) {
				s.silent.Store(true)
				s.Close()
				return
			}
		}
	}
}
