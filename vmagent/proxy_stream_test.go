package vmagent

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"wscompute/mux"
	"wscompute/policy"
)

type proxyOpenResult struct {
	st  *mux.Stream
	err error
}

func proxySessionPair(t *testing.T) (*mux.Session, *mux.Session) {
	t.Helper()
	a, b := net.Pipe()
	left := mux.New(a, mux.Config{Initiator: true})
	right := mux.New(b, mux.Config{})
	t.Cleanup(func() {
		_ = left.Close()
		_ = right.Close()
	})
	return left, right
}

func proxyOpen(t *testing.T, s *mux.Session, target string) (<-chan proxyOpenResult, context.Context, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	result := make(chan proxyOpenResult, 1)
	go func() {
		st, err := s.Open(ctx, target)
		result <- proxyOpenResult{st: st, err: err}
	}()
	return result, ctx, cancel
}

func proxyAccept(t *testing.T, s *mux.Session, ctx context.Context, target string) *mux.Stream {
	t.Helper()
	st, err := s.Accept(ctx)
	if err != nil || st == nil || st.Target() != target {
		t.Fatalf("Accept(%q) = %v, %v", target, st, err)
	}
	return st
}

func TestProxyStreamRelaysWithInjectedDialer(t *testing.T) {
	client, server := proxySessionPair(t)
	target := "egress:example.com:443"
	open, ctx, cancel := proxyOpen(t, client, target)
	defer cancel()
	incoming := proxyAccept(t, server, ctx, target)

	dialPeer, proxySide := net.Pipe()
	dialCalled := make(chan struct{}, 1)
	proxyDone := make(chan error, 1)
	go func() {
		proxyDone <- ProxyStream(ctx, incoming, func(got context.Context, host string, port int) (net.Conn, error) {
			if got != ctx || host != "example.com" || port != 443 {
				t.Errorf("dial args = %v, %q, %d", got, host, port)
			}
			dialCalled <- struct{}{}
			return proxySide, nil
		})
	}()
	select {
	case <-dialCalled:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case result := <-open:
		if result.err != nil || result.st == nil {
			t.Fatalf("Open = %v, %v", result.st, result.err)
		}
		muxSide := result.st
		if _, err := muxSide.Write([]byte("to dialer")); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, len("to dialer"))
		if _, err := io.ReadFull(dialPeer, buf); err != nil || string(buf) != "to dialer" {
			t.Fatalf("dialer read = %q, %v", buf, err)
		}
		if _, err := dialPeer.Write([]byte("from dialer")); err != nil {
			t.Fatal(err)
		}
		buf = make([]byte, len("from dialer"))
		if _, err := io.ReadFull(muxSide, buf); err != nil || string(buf) != "from dialer" {
			t.Fatalf("mux read = %q, %v", buf, err)
		}
		cancel()
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_ = dialPeer.Close()
	if err := <-proxyDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("ProxyStream = %v", err)
	}
}

func TestProxyStreamRejectsInvalidTargetBeforeDial(t *testing.T) {
	client, server := proxySessionPair(t)
	target := "egress:10.0.0.1:443"
	open, ctx, cancel := proxyOpen(t, client, target)
	defer cancel()
	incoming := proxyAccept(t, server, ctx, target)
	dialed := false
	err := ProxyStream(ctx, incoming, func(context.Context, string, int) (net.Conn, error) {
		dialed = true
		return nil, nil
	})
	if !errors.Is(err, policy.ErrBlockedEgressIP) || dialed {
		t.Fatalf("ProxyStream = %v, dialed=%v", err, dialed)
	}
	result := <-open
	var refused *mux.RefusedError
	if !errors.As(result.err, &refused) || refused.Reason != "invalid egress target" {
		t.Fatalf("Open error = %v", result.err)
	}
}

func TestProxyStreamRejectsDialFailure(t *testing.T) {
	client, server := proxySessionPair(t)
	target := "egress:example.com:443"
	open, ctx, cancel := proxyOpen(t, client, target)
	defer cancel()
	incoming := proxyAccept(t, server, ctx, target)
	dialErr := errors.New("offline dial")
	err := ProxyStream(ctx, incoming, func(context.Context, string, int) (net.Conn, error) {
		return nil, dialErr
	})
	if !errors.Is(err, dialErr) {
		t.Fatalf("ProxyStream = %v", err)
	}
	result := <-open
	var refused *mux.RefusedError
	if !errors.As(result.err, &refused) || refused.Reason != "egress dial failed" {
		t.Fatalf("Open error = %v", result.err)
	}
}

func TestProxyStreamRequiresDependencies(t *testing.T) {
	if !errors.Is(ProxyStream(context.Background(), nil, nil), ErrProxyStreamNil) {
		t.Fatal("nil stream was accepted")
	}
	client, server := proxySessionPair(t)
	open, ctx, cancel := proxyOpen(t, client, "egress:example.com:443")
	defer cancel()
	incoming := proxyAccept(t, server, ctx, "egress:example.com:443")
	if !errors.Is(ProxyStream(ctx, incoming, nil), ErrProxyDialerNil) {
		t.Fatal("nil dialer was accepted")
	}
	_ = incoming.Close()
	_ = <-open
}
