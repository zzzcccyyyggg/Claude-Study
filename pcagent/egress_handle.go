package pcagent

import (
	"context"
	"errors"
	"net"
	"time"
	"wscompute/mux"
	"wscompute/policy"
)

const egressIdleTimeout = 10 * time.Minute

// handleEgress is the live stream boundary recovered from pc-agent.  It is
// kept separate from the offline frame handler.  Callers must supply a
// dialer that has already been selected for the deployment.
func handleEgress(ctx context.Context, st *mux.Stream, dial dialEgressFunc) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if st == nil {
		return errors.New("pcagent: nil egress stream")
	}
	host, port, err := policy.ParseEgressTarget(st.Target())
	if err != nil {
		_ = st.Refuse("bad_target")
		return err
	}
	if dial == nil {
		_ = st.Refuse("dial_unavailable")
		return errors.New("pcagent: egress dialer unavailable")
	}
	conn, err := dial(ctx, host, port)
	if err != nil {
		_ = st.Refuse("dial_failed")
		return err
	}
	if conn == nil {
		_ = st.Refuse("dial_failed")
		return errors.New("pcagent: egress dialer returned nil")
	}
	defer conn.Close()
	if err := st.Confirm(); err != nil {
		return err
	}
	return mux.Relay(ctx, st, asHalfCloser(conn), egressIdleTimeout)
}

type connHalfCloser struct{ net.Conn }

func (c connHalfCloser) CloseWrite() error {
	if tcp, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return tcp.CloseWrite()
	}
	return nil
}

func asHalfCloser(conn net.Conn) mux.HalfCloser {
	if st, ok := conn.(mux.HalfCloser); ok {
		return st
	}
	return connHalfCloser{Conn: conn}
}
