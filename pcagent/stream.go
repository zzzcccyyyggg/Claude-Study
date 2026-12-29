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

func run(parent context.Context, name string, uid uint32, idle time.Duration, dial dialLocal) error {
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
		conn, err := dial(ctx, name, uid)
		if err == nil {
			stop := context.AfterFunc(ctx, func() { conn.Close() })
			err = streamHandshake(conn)
			if err == nil {
				connected = true
				delay = time.Second
				_ = serveWorkspace(activeConn{Conn: conn, activity: a}, a, PortIdleTimeout)
			}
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
