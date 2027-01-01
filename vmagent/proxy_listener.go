package vmagent

import (
	"errors"
	"net"
)

var errNilProxyListener = errors.New("vmagent: nil proxy listener")

// Accept wraps the original listener boundary. A non-nil slots channel is a
// token semaphore. One token is consumed for each accepted client and returned
// after proxyClient.Close closes the underlying socket. A closed slots channel
// rejects the just-accepted connection and continues accepting, matching the
// guest listener's retry shape. A nil channel means that the caller chose an
// unlimited injected listener.
func (l *proxyListener) Accept() (net.Conn, error) {
	if l == nil || l.TCPListener == nil {
		return nil, errNilProxyListener
	}
	for {
		conn, err := l.TCPListener.AcceptTCP()
		if err != nil {
			return nil, err
		}
		release, ok := l.takeProxySlot()
		if !ok {
			_ = conn.Close()
			continue
		}
		client := newProxyClient(conn, release)
		if l.idle > 0 {
			go client.expire(l.idle)
		}
		return client, nil
	}
}

func (l *proxyListener) takeProxySlot() (func(), bool) {
	if l.slots == nil {
		return nil, true
	}
	_, ok := <-l.slots
	if !ok {
		return nil, false
	}
	return func() {
		defer func() { _ = recover() }()
		l.slots <- struct{}{}
	}, true
}
