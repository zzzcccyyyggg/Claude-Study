package vmagent

import (
	"net"
	"sync/atomic"
	"testing"
	"time"
)

type proxyHalfPipe struct{ net.Conn }

func (p proxyHalfPipe) CloseWrite() error { return p.Conn.Close() }

func newProxyHalfPair(t *testing.T) (*proxyClient, net.Conn) {
	t.Helper()
	left, right := net.Pipe()
	c := newProxyClient(proxyHalfPipe{Conn: left}, nil)
	t.Cleanup(func() {
		_ = c.Close()
		_ = right.Close()
	})
	return c, right
}

func TestProxyClientTouchesReadAndWrite(t *testing.T) {
	c, peer := newProxyHalfPair(t)
	before := c.last
	time.Sleep(time.Millisecond)
	go func() { _, _ = peer.Write([]byte("read")) }()
	buf := make([]byte, 4)
	if n, err := c.Read(buf); err != nil || n != len(buf) {
		t.Fatalf("Read = %d, %v", n, err)
	}
	if !c.last.After(before) {
		t.Fatal("read did not touch idle timestamp")
	}
	before = c.last
	time.Sleep(time.Millisecond)
	readDone := make(chan struct{})
	go func() {
		buf := make([]byte, 5)
		_, _ = peer.Read(buf)
		close(readDone)
	}()
	if n, err := c.Write([]byte("write")); err != nil || n != 5 {
		t.Fatalf("Write = %d, %v", n, err)
	}
	<-readDone
	if !c.last.After(before) {
		t.Fatal("write did not touch idle timestamp")
	}
}

func TestProxyClientCloseReleasesOnce(t *testing.T) {
	left, right := net.Pipe()
	var released atomic.Int32
	c := newProxyClient(proxyHalfPipe{Conn: left}, func() { released.Add(1) })
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	_ = right.Close()
	if got := released.Load(); got != 1 {
		t.Fatalf("release count = %d", got)
	}
}

func TestProxyClientExpiresIdleConnection(t *testing.T) {
	left, right := net.Pipe()
	var released atomic.Int32
	c := newProxyClient(proxyHalfPipe{Conn: left}, func() { released.Add(1) })
	done := make(chan struct{})
	go func() {
		c.expire(20 * time.Millisecond)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("expire did not return")
	}
	_ = right.Close()
	if got := released.Load(); got != 1 {
		t.Fatalf("release count = %d", got)
	}
}
