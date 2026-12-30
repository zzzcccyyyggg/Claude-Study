package gate

import (
	"context"
	"errors"
	"net"
	"slices"

	"wscompute/pcagent"
	"wscompute/proto"
)

// A local control pipe is distinct from the external control socket. It
// never enables exec, handles payloads or changes the tool receipt channel.
type localPortPipe struct {
	net.Conn
	epoch *portEpoch
}

func (g *Gate) localPortLocked() *localPortPipe {
	if g.stream == nil {
		return nil
	}
	p, _ := g.stream.station.(*localPortPipe)
	return p
}

func localPortPermitted(st proto.PcStatus) bool {
	return st.Online && !st.Paused && st.StreamSupported && st.VMPortSupported && st.VMFilesSupported &&
		!st.VMExecSupported && st.VMState == "running" && (st.VMWebSharing == nil || *st.VMWebSharing) &&
		slices.Contains(st.Effective, "native") && slices.Contains(st.Effective, "task")
}

// OpenLocalPortStream is an explicit opt-in for a paired synthetic VM file
// station. The context bounds admission only. The stream belongs to the
// station and repeated admission must preserve existing registrations.
func (r *Replay) OpenLocalPortStream(ctx context.Context) error {
	if r.control != nil || r.peer == nil {
		return errors.New("local VM port channel unavailable")
	}
	g := r.peer
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-g.sess.Done():
		return net.ErrClosed
	default:
	}
	snap := r.State
	snap.Caps, snap.Station = g.sess.Caps, g.status
	if !localPortPermitted(snap.Status()) {
		if g.localPortLocked() != nil {
			g.revokeStreamLocked()
		}
		return errors.New("local VM port policy denied")
	}
	if g.stream != nil {
		if g.localPortLocked() == nil {
			return errors.New("another workspace stream is active")
		}
		if g.stream.ctx.Err() == nil {
			return nil
		}
		g.revokeStreamLocked()
	}
	conn, stopped := pcagent.NewLocalPortPipe()
	pipe := &localPortPipe{Conn: conn, epoch: newPortEpoch(conn)}
	life, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		pipe.epoch.read()
		cancel()
		conn.Close()
		<-stopped
	}()
	// Neither endpoint takes g.mu. Close the pipe before waiting, including
	// when an operation is blocked on a partial frame or a response.
	g.stream = &workspaceStream{ctx: life, station: pipe, active: true, cancel: func() {
		cancel()
		conn.Close()
		<-done
	}}
	return nil
}

// CloseLocalPortStream releases the private pipe without affecting a
// negotiated non-local stream or closing the station's ordinary controls.
func (r *Replay) CloseLocalPortStream() {
	if g := r.peer; g != nil {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.localPortLocked() != nil {
			g.revokeStreamLocked()
		}
	}
}
