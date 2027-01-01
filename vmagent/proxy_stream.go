package vmagent

import (
	"context"
	"errors"
	"net"

	"wscompute/mux"
)

// ProxyDialer is the only side-effectful dependency accepted by ProxyStream.
// Production code can provide a policy-aware dialer, while tests and offline
// replays can inject an in-memory connection. ProxyStream itself never resolves
// names or creates a socket.
type ProxyDialer func(context.Context, string, int) (net.Conn, error)

var (
	ErrProxyStreamNil = errors.New("vmagent: nil proxy stream")
	ErrProxyDialerNil = errors.New("vmagent: nil proxy dialer")
	ErrProxyConnNil   = errors.New("vmagent: proxy dialer returned nil connection")
)

// proxyConn adapts net.Conn to mux.HalfCloser. TCP connections expose
// CloseWrite, while simple test connections such as net.Pipe do not. Closing
// the connection is the only safe fallback when a half-close is unavailable.
type proxyConn struct{ net.Conn }

func (c proxyConn) CloseWrite() error {
	if h, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return h.CloseWrite()
	}
	return c.Conn.Close()
}

func refuseProxyStream(st *mux.Stream, reason string, cause error) error {
	if e := st.Refuse(reason); e != nil {
		return errors.Join(cause, e)
	}
	return cause
}

// ProxyStream handles one already-accepted egress stream. It validates the
// egress target, invokes the injected dialer, confirms the mux stream only
// after dialing succeeds, and then relays bytes in both directions. Invalid
// targets and dial failures are sent back as a mux refusal. No listener,
// resolver, or real network endpoint is created by this helper.
func ProxyStream(ctx context.Context, st *mux.Stream, dial ProxyDialer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if st == nil {
		return ErrProxyStreamNil
	}
	if dial == nil {
		return ErrProxyDialerNil
	}
	host, port, err := ParseProxyTarget(st.Target())
	if err != nil {
		return refuseProxyStream(st, "invalid egress target", err)
	}
	if err := ctx.Err(); err != nil {
		return refuseProxyStream(st, "context canceled", err)
	}
	conn, err := dial(ctx, host, port)
	if err != nil {
		return refuseProxyStream(st, "egress dial failed", err)
	}
	if conn == nil {
		return refuseProxyStream(st, "egress dial failed", ErrProxyConnNil)
	}
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return refuseProxyStream(st, "context canceled", err)
	}
	if err := st.Confirm(); err != nil {
		_ = conn.Close()
		return err
	}
	defer conn.Close()
	return mux.Relay(ctx, st, proxyConn{Conn: conn}, 0)
}
