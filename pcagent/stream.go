package pcagent

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"time"
	"wscompute/proto"
)

var ErrNotReady = errors.New("算力站流连接暂未就绪")

// openStream performs one identity-checked stream attempt. The caller owns a
// successful connection and must call the returned stop function after the
// stream ends. Keeping the cancellation hook alive for the whole stream lets
// an idle expiry interrupt a blocked mux read.
func openStream(ctx context.Context, name string, uid uint32, dial dialLocal) (net.Conn, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	conn, err := dial(ctx, name, uid)
	if err != nil {
		return nil, func() {}, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	err = streamHandshake(conn)
	if err != nil {
		stop()
		_ = conn.Close()
		return nil, func() {}, err
	}
	return conn, func() { stop() }, nil
}

func streamHandshake(c net.Conn) error {
	if err := c.SetDeadline(time.Now().Add(70 * time.Second)); err != nil {
		return err
	}
	req, err := proto.NewMsg("stream.pc", 1, struct{}{})
	if err != nil {
		return err
	}
	if err = proto.WriteMsg(c, req); err != nil {
		return err
	}
	resp, err := proto.ReadMsg(c)
	if err != nil {
		return err
	}
	if resp.ID != req.ID {
		return ErrRefused
	}
	if resp.T == "error" {
		var body proto.ErrorBody
		if resp.Decode(&body) == nil {
			switch body.Code {
			case "busy", "offline", "expired":
				return ErrNotReady
			}
		}
		return ErrRefused
	}
	var body map[string]json.RawMessage
	if resp.T != "reply" || resp.Decode(&body) != nil || body == nil || len(body) != 0 {
		return ErrRefused
	}
	return c.SetDeadline(time.Time{})
}

type dialLocal func(context.Context, string, uint32) (net.Conn, error)

// RunWithDial runs the same stream lifecycle as Run with an explicitly
// supplied local transport. It is intended for integration adapters and
// disposable test fixtures that already performed their own route and peer
// checks. The normal pc-agent command always uses Run, which performs the
// deployment-path and Unix peer-credential checks before dialing.
func RunWithDial(ctx context.Context, name string, uid uint32, dial func(context.Context, string, uint32) (net.Conn, error)) error {
	if dial == nil {
		return ErrRefused
	}
	return run(ctx, name, uid, IdleTimeout, dial)
}

func run(parent context.Context, name string, uid uint32, idle time.Duration, dial dialLocal) error {
	// Public adapters may pass a nil context.  The context package rejects a
	// nil parent in WithCancel, so normalize it before constructing the run
	// lifecycle.  This also keeps the injected dial callback on a usable
	// context and matches openStream's nil-context behavior.
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	a := new(activity)
	a.touch()
	if idle > 0 {
		go a.expire(ctx, idle, cancel)
	}
	connected := false
	delay := time.Second
	for ctx.Err() == nil {
		conn, stop, err := openStream(ctx, name, uid, dial)
		if err == nil {
			connected = true
			delay = time.Second
			_ = serveWorkspace(activeConn{Conn: conn, activity: a}, a, PortIdleTimeout)
			stop()
			conn.Close()
		}
		if ctx.Err() != nil {
			return nil
		}
		if err != nil && (!connected || errors.Is(err, ErrRefused)) {
			return err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		delay = min(30*time.Second, delay*2)
	}
	return nil
}
