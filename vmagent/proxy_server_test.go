package vmagent

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestStartProxyHTTPRequiresExplicitHandler(t *testing.T) {
	if _, err := StartProxyHTTP(context.Background(), ProxyHTTPConfig{}); !errors.Is(err, ErrProxyHTTPHandlerNil) {
		t.Fatalf("StartProxyHTTP without handler = %v", err)
	}
}

func TestStartProxyHTTPRejectsNonLoopback(t *testing.T) {
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for _, addr := range []string{"0.0.0.0:3128", "192.0.2.1:3128", "[::1]:3128", "127.0.0.1", "127.0.0.1:bad"} {
		if _, err := StartProxyHTTP(context.Background(), ProxyHTTPConfig{ListenAddr: addr, Handler: h}); err == nil {
			t.Fatalf("StartProxyHTTP accepted %q", addr)
		}
	}
}

func TestStartProxyHTTPDefaultsAndServes(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte("ok"))
	})
	p, err := StartProxyHTTP(context.Background(), ProxyHTTPConfig{ListenAddr: "127.0.0.1:0", Handler: h})
	if err != nil {
		t.Fatal(err)
	}
	if p.server.ReadHeaderTimeout != defaultProxyHTTPHeaderWait || p.server.IdleTimeout != defaultProxyHTTPIdle || p.server.MaxHeaderBytes != defaultProxyHTTPHeaders {
		t.Fatalf("defaults = %#v", p.server)
	}
	got := p.Addr().String()
	if !strings.HasPrefix(got, "127.0.0.1:") {
		t.Fatalf("Addr = %q", got)
	}
	resp, err := http.Get("http://" + got + "/health")
	if err != nil {
		_ = p.Close()
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = p.Close()
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestStartProxyHTTPCancellationStopsServer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p, err := StartProxyHTTP(ctx, ProxyHTTPConfig{
		ListenAddr:          "127.0.0.1:0",
		Handler:             http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
		GracefulStopTimeout: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-p.Done():
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("proxy server did not stop after context cancellation")
	}
	if p.listener == nil {
		t.Fatal("listener was not created")
	}
}

func TestStartProxyHTTPUsesRecoveredDefaultAddress(t *testing.T) {
	var network, address string
	p, err := StartProxyHTTP(context.Background(), ProxyHTTPConfig{
		Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
		Listen: func(gotNetwork, gotAddress string) (net.Listener, error) {
			network, address = gotNetwork, gotAddress
			return net.Listen("tcp4", "127.0.0.1:0")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if network != "tcp4" || address != defaultProxyHTTPAddr {
		t.Fatalf("listen = %q %q", network, address)
	}
}

func TestStartProxyHTTPRejectsInjectedNonLoopbackListener(t *testing.T) {
	ln, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Skipf("cannot bind wildcard test listener: %v", err)
	}
	defer ln.Close()
	_, err = StartProxyHTTP(context.Background(), ProxyHTTPConfig{
		ListenAddr: "127.0.0.1:0",
		Handler:    http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
		Listen: func(string, string) (net.Listener, error) {
			return ln, nil
		},
	})
	if !errors.Is(err, ErrProxyHTTPAddress) {
		t.Fatalf("wildcard listener error = %v", err)
	}
}
