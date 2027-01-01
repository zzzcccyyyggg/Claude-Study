package vmagent

import (
	"errors"
	"net"
	"testing"
	"time"
)

func TestProxyListenerAcceptUsesSlotAndReleasesAfterClose(t *testing.T) {
	ln := listenProxyTCP(t)
	slots := make(chan struct{}, 1)
	slots <- struct{}{}
	l := &proxyListener{TCPListener: ln, slots: slots, idle: time.Minute}
	peer := dialProxyTCP(t, ln.Addr())
	accepted, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	client, ok := accepted.(*proxyClient)
	if !ok {
		t.Fatalf("accepted type %T, want *proxyClient", accepted)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-slots:
	default:
		t.Fatal("proxy slot was not released")
	}
	_ = peer.Close()
}

func TestProxyListenerAcceptClosedSlotsClosesConnection(t *testing.T) {
	ln := listenProxyTCP(t)
	slots := make(chan struct{})
	close(slots)
	l := &proxyListener{TCPListener: ln, slots: slots}
	peer := dialProxyTCP(t, ln.Addr())
	accepted := make(chan error, 1)
	go func() {
		_, err := l.Accept()
		accepted <- err
	}()
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 1)
	if _, err := peer.Read(buf); err == nil {
		t.Fatal("closed slots left accepted connection open")
	}
	_ = ln.Close()
	select {
	case err := <-accepted:
		if err == nil {
			t.Fatal("Accept returned nil after listener close")
		}
	case <-time.After(time.Second):
		t.Fatal("Accept did not stop after listener close")
	}
}

func TestProxyListenerNil(t *testing.T) {
	var l *proxyListener
	if _, err := l.Accept(); !errors.Is(err, errNilProxyListener) {
		t.Fatalf("Accept error = %v", err)
	}
}

func listenProxyTCP(t *testing.T) *net.TCPListener {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

func dialProxyTCP(t *testing.T, addr net.Addr) *net.TCPConn {
	t.Helper()
	peer, err := net.DialTCP("tcp4", nil, addr.(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	return peer
}
