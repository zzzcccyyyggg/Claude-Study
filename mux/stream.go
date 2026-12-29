package mux

import (
	"encoding/binary"
	"io"
)

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
func (st *Stream) Target() string { return st.target }
func (st *Stream) ID() uint32     { return st.id }
func (st *Stream) resetLocked(err error) {
	if st.resetErr != nil {
		return
	}
	st.resetErr = err
	st.buf = nil
	close(st.resetDone)
	st.forgetLocked()
}
func (st *Stream) Confirm() error { return st.decide(Accepted, "") }
func (st *Stream) Refuse(reason string) error {
	if len(reason) > 1024 {
		reason = reason[:1024]
	}
	return st.decide(Refused, reason)
}
func (st *Stream) decide(kind byte, reason string) error {
	st.wcall.Lock()
	defer st.wcall.Unlock()
	s := st.s
	s.mu.Lock()
	if !st.incoming || st.opened || st.resetErr != nil {
		s.mu.Unlock()
		return io.ErrClosedPipe
	}
	if kind == Accepted {
		st.opened = true
	} else {
		st.resetLocked(&RefusedError{Reason: reason})
	}
	s.mu.Unlock()
	return s.writeFrame(kind, st.id, []byte(reason))
}
func (st *Stream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s := st.s
	for {
		s.mu.Lock()
		if st.resetErr != nil || !st.opened {
			s.mu.Unlock()
			return 0, io.ErrClosedPipe
		}
		if len(st.buf) > 0 {
			n := copy(p, st.buf)
			st.buf = st.buf[n:]
			if len(st.buf) == 0 {
				st.buf = nil
			} else {
				signal(st.readCh)
			}
			st.unacked += n
			credit := 0
			if !st.remoteFin && (st.unacked >= MaxFrame || len(st.buf) == 0) {
				credit = st.unacked
				st.unacked = 0
				st.recvLeft += credit
			}
			s.mu.Unlock()
			if credit != 0 {
				var b [4]byte
				binary.BigEndian.PutUint32(b[:], uint32(credit))
				if e := s.writeFrame(Window, st.id, b[:]); e != nil {
					return n, e
				}
			}
			return n, nil
		}
		if st.remoteFin {
			signal(st.readCh)
			s.mu.Unlock()
			return 0, io.EOF
		}
		if s.err != nil {
			s.mu.Unlock()
			return 0, s.err
		}
		s.mu.Unlock()
		select {
		case <-st.readCh:
		case <-st.resetDone:
		case <-s.done:
		}
	}
}
func (st *Stream) Write(p []byte) (int, error) {
	st.wcall.Lock()
	defer st.wcall.Unlock()
	s := st.s
	sent := 0
	for len(p) > 0 {
		s.mu.Lock()
		if st.resetErr != nil || st.localFin || !st.opened {
			s.mu.Unlock()
			return sent, io.ErrClosedPipe
		}
		if s.err != nil {
			s.mu.Unlock()
			return sent, s.err
		}
		n := min(len(p), st.sendWindow, MaxFrame)
		st.sendWindow -= n
		s.mu.Unlock()
		if n == 0 {
			select {
			case <-st.writeCh:
			case <-st.resetDone:
			case <-s.done:
			}
			continue
		}
		if e := s.writeFrame(Data, st.id, p[:n]); e != nil {
			return sent, e
		}
		sent += n
		p = p[n:]
	}
	return sent, nil
}
func (st *Stream) CloseWrite() error {
	st.wcall.Lock()
	defer st.wcall.Unlock()
	s := st.s
	s.mu.Lock()
	if st.resetErr != nil || !st.opened {
		s.mu.Unlock()
		return io.ErrClosedPipe
	}
	if st.localFin {
		s.mu.Unlock()
		return nil
	}
	st.localFin = true
	if st.remoteFin {
		st.forgetLocked()
	}
	s.mu.Unlock()
	return s.writeFrame(Fin, st.id, nil)
}
func (st *Stream) Close() error {
	s := st.s
	if st.id == 0 {
		return s.Close()
	}
	// Do not wait for wcall. A writer may be waiting for more credit.
	s.mu.Lock()
	if st.resetErr != nil || st.localFin && st.remoteFin {
		s.mu.Unlock()
		return nil
	}
	st.resetLocked(io.ErrClosedPipe)
	s.mu.Unlock()
	return s.writeFrame(Reset, st.id, nil)
}
