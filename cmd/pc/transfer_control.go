package main

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"sync"
	"time"
)

// The gate expires idle PC control sockets after five minutes. Progress
// travels on a separate data socket. Leave some headroom for scheduling
// and for the original reply to reach us before the idle clock starts.
const transferControlIdle = 4*time.Minute + 30*time.Second

type transferControlDial func(context.Context, string, time.Duration) (*client, error)

// One command owns requests, deadlines and completion marks. Only Close
// runs concurrently, via the sync interrupt handler. Keep a stable object
// in client.conn so that handler always reaches the active socket or dial.
type transferControl struct {
	net.Conn
	route  string
	dial   transferControlDial
	now    func() time.Time
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex

	lastReply time.Time
	completed bool
	deadline  time.Time
}

func (c *client) watchTransferControl(path string) {
	// An injected station dialer may supply an in-memory transport.
	// Never replace it with a system dial, even if it names a real path.
	if _, ok := c.conn.(*net.UnixConn); ok && c.route == path {
		c.conn = newTransferControl(c.conn, path, connectContext, time.Now)
	}
}

func newTransferControl(conn net.Conn, path string, dial transferControlDial, now func() time.Time) *transferControl {
	ctx, cancel := context.WithCancel(context.Background())
	return &transferControl{Conn: conn, route: path, dial: dial, now: now, ctx: ctx, cancel: cancel}
}

func (p *transferControl) Close() error {
	p.cancel()
	p.mu.Lock()
	conn := p.Conn
	p.mu.Unlock()
	return conn.Close()
}

func (p *transferControl) due() bool {
	return p.completed && !p.lastReply.IsZero() && p.now().Sub(p.lastReply) >= transferControlIdle
}

// nativeRequest applies its absolute deadline before client.call. An
// expired socket may already reject SetDeadline, so keep this deadline
// for the replacement instead. Setting a deadline never opens a socket.
func (p *transferControl) SetDeadline(d time.Time) error {
	p.deadline = d
	if p.due() {
		return p.ctx.Err()
	}
	return p.Conn.SetDeadline(d)
}

func (p *transferControl) beforeRequest(c *client) error {
	if !p.completed {
		return nil
	}
	renew := p.due()
	p.completed = false
	if !renew {
		return nil
	}

	// Consume the mark exactly once, before assigning the request ID.
	// A dial failure also retires this socket. Nothing above the wire
	// can replay an unacknowledged registration, commit or sum here.
	old := p.Conn
	defer old.Close()
	if p.route == "" || c.route != p.route || !filepath.IsAbs(p.route) || filepath.Clean(p.route) != p.route {
		return errors.New("文件传输的算力站路径不一致")
	}
	ctx := p.ctx
	if !p.deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, p.deadline)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	next, err := p.dial(ctx, p.route, 10*time.Second)
	if err != nil {
		if next != nil && next.conn != nil {
			next.close()
		}
		return err
	}
	if next == nil || next.conn == nil {
		return errors.New("文件传输的控制连接为空")
	}
	if next.route != p.route || next.next != 0 {
		next.close()
		return errors.New("文件传输的算力站连接不一致")
	}
	if !p.deadline.IsZero() {
		if err := next.conn.SetDeadline(p.deadline); err != nil {
			next.close()
			return err
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		next.close()
		return err
	}
	p.Conn = next.conn
	c.next = 0
	return nil
}
