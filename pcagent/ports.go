package pcagent

import (
	"net"
	"time"
	"wscompute/mux"
	"wscompute/proto"
)

// pcagent.run supplies 24 hours to serveWorkspace even when the process
// idle timer is disabled by --keep. The offline variant owns reservations
// only. It never binds a port or forwards traffic.
const PortIdleTimeout = 24 * time.Hour

// NewLocalPortPipe starts the control-frame handler on a private in-memory
// pipe. Closing the returned endpoint releases all reservations. The channel
// closes after both the handler and its frame reader have stopped.
func NewLocalPortPipe() (net.Conn, <-chan struct{}) {
	local, agent := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = serveWorkspace(agent, new(activity), PortIdleTimeout)
	}()
	return local, done
}

type portReservation struct {
	number   int
	deadline time.Time
	release  func()
}
type offlinePortTable map[uint32]portReservation

func (p offlinePortTable) release(id uint32) bool {
	r, ok := p[id]
	if !ok {
		return false
	}
	delete(p, id)
	r.release()
	return true
}
func (p offlinePortTable) releaseAll() {
	for id := range p {
		p.release(id)
	}
}
func (p offlinePortTable) open(f mux.Frame, load *activity, idle time.Duration) mux.Frame {
	reply := mux.Frame{Kind: mux.Refused, Stream: f.Stream, Data: []byte("offline")}
	n, ok := proto.ParseListenTarget(string(f.Data))
	if !ok {
		return reply
	}
	// workspacePorts.serve takes a listener slot before attempting to bind.
	if len(p) >= proto.MaxVMPorts {
		reply.Data = []byte("port_limit")
		return reply
	}
	for _, r := range p {
		if r.number == n {
			reply.Data = []byte("port_busy")
			return reply
		}
	}
	p[f.Stream] = portReservation{number: n, deadline: time.Now().Add(idle), release: load.hold()}
	return mux.Frame{Kind: mux.Accepted, Stream: f.Stream}
}
func (p offlinePortTable) nextExpiry() time.Time {
	var next time.Time
	for _, r := range p {
		if next.IsZero() || r.deadline.Before(next) {
			next = r.deadline
		}
	}
	return next
}

// The reader owns framing, including a partial header or payload. The
// control loop owns reservations and all writes. A timer firing in the
// middle of a frame therefore cannot discard bytes or interleave replies.
func serveWorkspace(conn net.Conn, load *activity, idle time.Duration) error {
	type event struct {
		frame mux.Frame
		err   error
	}
	input := make(chan event)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			frame, err := mux.ReadFrame(conn)
			select {
			case input <- event{frame, err}:
			case <-stop:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() { close(stop); conn.Close(); <-done }()
	send := func(f mux.Frame) error {
		if err := conn.SetWriteDeadline(time.Now().Add(30 * time.Second)); err != nil {
			return err
		}
		return mux.WriteFrame(conn, f)
	}
	var last uint32
	ports := offlinePortTable{}
	defer ports.releaseAll()
	timer := time.NewTimer(idle)
	defer timer.Stop()
	for {
		var expiry <-chan time.Time
		if next := ports.nextExpiry(); !next.IsZero() {
			timer.Reset(time.Until(next))
			expiry = timer.C
		} else {
			timer.Stop()
		}
		select {
		case now := <-expiry:
			for id, res := range ports {
				if res.deadline.After(now) {
					continue
				}
				ports.release(id)
				if err := send(mux.Frame{Kind: mux.Reset, Stream: id}); err != nil {
					return err
				}
			}
		case event := <-input:
			if event.err != nil {
				return event.err
			}
			f := event.frame
			if f.Stream == 0 && f.Kind == mux.Fin {
				return nil
			}
			if f.Stream%2 != 1 {
				return mux.ErrProtocol
			}
			if f.Kind == mux.Open {
				if f.Stream <= last {
					return mux.ErrProtocol
				}
				last = f.Stream
				if err := send(ports.open(f, load, idle)); err != nil {
					return err
				}
				continue
			}
			if f.Stream > last || f.Kind == mux.Accepted || f.Kind == mux.Refused {
				return mux.ErrProtocol
			}
			// Session.lookup tolerates in-flight frames for forgotten peer IDs.
			if _, ok := ports[f.Stream]; !ok {
				continue
			}
			switch f.Kind {
			case mux.Fin:
				ports.release(f.Stream)
				if err := send(mux.Frame{Kind: mux.Fin, Stream: f.Stream}); err != nil {
					return err
				}
			case mux.Reset:
				ports.release(f.Stream)
			case mux.Data:
				// A listener reservation has no data endpoint. Cancel only this
				// stream and keep other registrations and the local session alive.
				ports.release(f.Stream)
				if err := send(mux.Frame{Kind: mux.Reset, Stream: f.Stream}); err != nil {
					return err
				}
			default:
				return mux.ErrProtocol
			}
		}
	}
}
