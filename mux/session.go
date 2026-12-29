// Multiplex an already connected local byte pipe. Targets are opaque to mux.
// The offline station adapter only dispatches the two VM file operations.
package mux

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
	"unicode/utf8"
)

const (
	initialWindow = 256 << 10
	maxStreams    = 256
	maxCredit     = 1 << 30
)

func (e *RefusedError) Error() string { return "mux: refused: " + e.Reason }

func New(c io.ReadWriteCloser, cfg Config) *Session {
	s := &Session{conn: c, cfg: cfg, streams: make(map[uint32]*Stream), nextLocal: 2, acceptq: make(chan *Stream, maxStreams), done: make(chan struct{})}
	if cfg.Initiator {
		s.nextLocal = 1
	}
	s.ctrl = s.addLocked(0, "", false)
	s.lastRecvNs.Store(time.Now().UnixNano())
	go s.readLoop()
	if cfg.ReadTimeout > 0 {
		go s.watchdog()
	}
	return s
}

// Session.mu protects stream state and counters. No pipe I/O or blocking
// channel operation may hold it. Each stream serializes writes separately.
func (s *Session) addLocked(id uint32, target string, in bool) *Stream {
	st := &Stream{s: s, id: id, target: target, incoming: in, recvLeft: initialWindow, sendWindow: initialWindow,
		opened: id == 0, counted: id != 0, resetDone: make(chan struct{}), openRes: make(chan error, 1), readCh: make(chan struct{}, 1), writeCh: make(chan struct{}, 1)}
	s.streams[id] = st
	if st.counted {
		if in {
			s.peerOpen++
		} else {
			s.localOpen++
		}
	}
	return st
}
func (st *Stream) forgetLocked() {
	if !st.counted {
		return
	}
	st.counted = false
	if st.incoming {
		st.s.peerOpen--
	} else {
		st.s.localOpen--
	}
	delete(st.s.streams, st.id)
}
func (s *Session) Done() <-chan struct{} { return s.done }
func (s *Session) Err() error            { s.mu.Lock(); defer s.mu.Unlock(); return s.err }
func (s *Session) Control() *Stream      { return s.ctrl }
func (s *Session) Close() error          { return s.fail(net.ErrClosed) }
func (s *Session) fail(err error) error {
	s.mu.Lock()
	if s.err != nil {
		s.mu.Unlock()
		return nil
	}
	s.err = err
	for _, st := range s.streams {
		// A clean transport EOF after FIN cannot invalidate a complete
		// message. Drop the session reference and allow the receiver to
		// drain it. No WINDOW update is needed once remoteFin is set.
		if errors.Is(err, io.EOF) && st.remoteFin && st.opened {
			st.localFin = true
			st.forgetLocked()
			continue
		}
		st.resetLocked(err)
	}
	clear(s.streams)
	for len(s.acceptq) > 0 {
		select {
		case <-s.acceptq:
		default:
		}
	}
	close(s.done)
	s.mu.Unlock()
	return s.conn.Close()
}
func (s *Session) watchdog() {
	timer := time.NewTimer(s.cfg.ReadTimeout)
	defer timer.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-timer.C:
			remaining := s.cfg.ReadTimeout - time.Since(time.Unix(0, s.lastRecvNs.Load()))
			if remaining <= 0 {
				s.fail(context.DeadlineExceeded)
				return
			}
			timer.Reset(remaining)
		}
	}
}
func (s *Session) writeFrame(kind byte, id uint32, b []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if e := s.Err(); e != nil {
		return e
	}
	if s.cfg.WriteTimeout > 0 {
		timer := time.AfterFunc(s.cfg.WriteTimeout, func() { s.fail(context.DeadlineExceeded) })
		defer timer.Stop()
	}
	e := WriteFrame(s.conn, Frame{Kind: kind, Stream: id, Data: b})
	if e != nil {
		s.fail(e)
	}
	return e
}
func (s *Session) open(ctx context.Context, target string) (*Stream, error) {
	if len(target) > 1024 || !utf8.ValidString(target) {
		return nil, ErrProtocol
	}
	// Preserve monotonically increasing OPEN order, even for parallel callers.
	s.openMu.Lock()
	defer s.openMu.Unlock()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	s.mu.Lock()
	if s.err != nil {
		s.mu.Unlock()
		return nil, s.err
	}
	if s.localOpen >= maxStreams || s.nextLocal >= 1<<31 {
		s.mu.Unlock()
		return nil, errors.New("mux: stream limit")
	}
	st := s.addLocked(s.nextLocal, target, false)
	s.nextLocal += 2
	s.mu.Unlock()
	return st, s.writeFrame(Open, st.id, []byte(target))
}
func (s *Session) Open(ctx context.Context, target string) (*Stream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The caller may cancel while a pipe write is blocked. Keep OPEN
	// and RESET ordered and let the session write timeout bound cleanup.
	type opening struct {
		st  *Stream
		err error
	}
	ready := make(chan opening)
	go func() {
		st, e := s.open(ctx, target)
		select {
		case ready <- opening{st, e}:
		case <-ctx.Done():
			if e == nil {
				st.Close()
			}
		case <-s.done:
		}
	}()
	var st *Stream
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		return nil, s.Err()
	case r := <-ready:
		if r.err != nil {
			return nil, r.err
		}
		st = r.st
	}
	select {
	case <-ctx.Done():
		go st.Close()
		return nil, ctx.Err()
	case <-s.done:
		return nil, s.Err()
	case <-st.resetDone:
		return nil, st.resetErr
	case e := <-st.openRes:
		if e != nil {
			return nil, e
		}
		return st, nil
	}
}
func (s *Session) Accept(ctx context.Context) (*Stream, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.done:
			return nil, s.Err()
		case st := <-s.acceptq:
			if e := s.Err(); e != nil {
				return nil, e
			}
			select {
			case <-st.resetDone:
				continue
			default:
				return st, nil
			}
		}
	}
}
func (s *Session) readLoop() {
	for {
		f, e := ReadFrame(s.conn)
		if e == nil {
			s.lastRecvNs.Store(time.Now().UnixNano())
			e = s.handle(f)
		}
		if e != nil {
			s.fail(e)
			return
		}
	}
}
func (s *Session) handle(f Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	id := f.Stream
	local := (id&1 == 1) == s.cfg.Initiator
	if f.Kind == Open {
		if local || id <= s.lastPeer || id >= 1<<31 || s.peerOpen >= maxStreams {
			return ErrProtocol
		}
		s.lastPeer = id
		// RESET may precede Accept. Drop only cancelled entries before
		// enqueueing another stream, preserving live OPEN order.
		if len(s.acceptq) == cap(s.acceptq) {
			var live []*Stream
			for len(s.acceptq) > 0 {
				select {
				case pending := <-s.acceptq:
					if pending.resetErr == nil {
						live = append(live, pending)
					}
				default:
				}
			}
			for _, pending := range live {
				s.acceptq <- pending
			}
		}
		st := s.addLocked(id, string(f.Data), true)
		select {
		case s.acceptq <- st:
			return nil
		default:
			return ErrProtocol
		}
	}
	if (f.Kind == Accepted || f.Kind == Refused) && !local {
		return ErrProtocol
	}
	st := s.streams[id]
	if st == nil {
		// An earlier RESET or simultaneous half-close can cross a late frame.
		if local && id < s.nextLocal || !local && id <= s.lastPeer {
			return nil
		}
		return ErrProtocol
	}
	switch f.Kind {
	case Accepted, Refused:
		if st.opened || st.incoming || f.Kind == Accepted && len(f.Data) != 0 || len(f.Data) > 1024 {
			return ErrProtocol
		}
		if f.Kind == Refused {
			st.resetLocked(&RefusedError{Reason: string(f.Data)})
		} else {
			st.opened = true
			st.openRes <- nil
		}
	case Reset:
		st.resetLocked(io.ErrClosedPipe)
	default:
		if !st.opened {
			return ErrProtocol
		}
		switch f.Kind {
		case Data:
			if st.remoteFin || len(f.Data) > st.recvLeft {
				return ErrProtocol
			}
			st.recvLeft -= len(f.Data)
			st.buf = append(st.buf, f.Data...)
			signal(st.readCh)
		case Window:
			n := binary.BigEndian.Uint32(f.Data)
			if n > uint32(maxCredit-st.sendWindow) {
				return ErrProtocol
			}
			st.sendWindow += int(n)
			signal(st.writeCh)
		case Fin:
			if st.remoteFin {
				return ErrProtocol
			}
			st.remoteFin = true
			if st.localFin {
				st.forgetLocked()
			}
			signal(st.readCh)
		default:
			return ErrProtocol
		}
	}
	return nil
}

// The replay's existing control handshake takes a net.Conn for deadlines.
// Adapt only stream zero. No listener, dialing or target resolution is used.
func (s *Session) ControlConn() net.Conn {
	a, b := net.Pipe()
	go func() { io.Copy(b, s.ctrl); b.Close(); s.Close() }()
	go func() { io.Copy(s.ctrl, b); b.Close(); s.Close() }()
	return a
}
