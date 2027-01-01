package vmagent

import (
	"errors"
	"time"
)

// newProxyClient wraps one accepted TCP connection without changing the
// generated layout of proxyClient. The listener supplies release to return a
// concurrency slot when the connection closes.
func newProxyClient(conn proxySocket, release func()) *proxyClient {
	return &proxyClient{
		proxySocket: conn,
		last:        time.Now(),
		done:        make(chan struct{}),
		release:     release,
	}
}

func (c *proxyClient) touch() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.last = time.Now()
	c.mu.Unlock()
}

func (c *proxyClient) Read(p []byte) (int, error) {
	if c == nil || c.proxySocket == nil {
		return 0, errors.New("vmagent: nil proxy client")
	}
	n, err := c.proxySocket.Read(p)
	if n > 0 {
		c.touch()
	}
	return n, err
}

func (c *proxyClient) Write(p []byte) (int, error) {
	if c == nil || c.proxySocket == nil {
		return 0, errors.New("vmagent: nil proxy client")
	}
	n, err := c.proxySocket.Write(p)
	if n > 0 {
		c.touch()
	}
	return n, err
}

// Close is idempotent. The release callback runs once, after the underlying
// socket is closed, so listener capacity cannot be returned while a client is
// still usable.
func (c *proxyClient) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	select {
	case <-c.done:
		c.mu.Unlock()
		return nil
	default:
		close(c.done)
	}
	release := c.release
	c.release = nil
	socket := c.proxySocket
	c.mu.Unlock()
	var err error
	if socket != nil {
		err = socket.Close()
	}
	if release != nil {
		release()
	}
	return err
}

// expire closes a client after idle has elapsed since the last successful
// read or write. The duration is supplied by proxyListener.Accept, matching
// the original closure shape while keeping policy out of this wrapper.
func (c *proxyClient) expire(idle time.Duration) {
	if c == nil || idle <= 0 {
		return
	}
	timer := time.NewTimer(idle)
	defer timer.Stop()
	for {
		select {
		case <-c.done:
			return
		case now := <-timer.C:
			c.mu.Lock()
			last := c.last
			c.mu.Unlock()
			remaining := idle - now.Sub(last)
			if remaining <= 0 {
				_ = c.Close()
				return
			}
			timer.Reset(remaining)
		}
	}
}
