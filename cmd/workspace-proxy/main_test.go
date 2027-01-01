package main

import (
	"io"
	"net"
	"testing"
	"time"
)

func TestParseProxyArgsMatchesDeployedBoundary(t *testing.T) {
	listen, target, err := parseProxyArgs([]string{"--listen", "127.0.0.2:6771", "--target", "10.200.1.2:6771"})
	if err != nil || listen.host != "127.0.0.2" || listen.port != 6771 || target.host != "10.200.1.2" || target.port != 6771 {
		t.Fatalf("parse = %#v, %#v, %v", listen, target, err)
	}
	for _, args := range [][]string{
		{"--listen", "0.0.0.0:6771", "--target", "10.200.1.2:6771"},
		{"--listen", "127.0.0.1:06771", "--target", "10.200.1.2:6771"},
		{"--listen", "127.0.0.1:6771", "--target", "010.200.1.2:6771"},
		{"--listen", "127.0.0.1:6771", "--target", "10.200.1.2:0"},
	} {
		if _, _, err := parseProxyArgs(args); err == nil {
			t.Fatalf("accepted invalid args %q", args)
		}
	}
}

func TestHandleProxyRelaysBothDirections(t *testing.T) {
	targetListener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer targetListener.Close()
	targetDone := make(chan error, 1)
	go func() {
		peer, acceptErr := targetListener.AcceptTCP()
		if acceptErr != nil {
			targetDone <- acceptErr
			return
		}
		defer peer.Close()
		buf := make([]byte, 4)
		if _, acceptErr = io.ReadFull(peer, buf); acceptErr != nil || string(buf) != "ping" {
			targetDone <- acceptErr
			return
		}
		_, acceptErr = peer.Write([]byte("pong"))
		targetDone <- acceptErr
	}()

	// handleProxy requires a TCP connection. Use a real loopback listener for
	// the client side, then hand the accepted TCP connection to the helper.
	frontend, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer frontend.Close()
	frontendDone := make(chan error, 1)
	go func() {
		accepted, acceptErr := frontend.AcceptTCP()
		if acceptErr != nil {
			frontendDone <- acceptErr
			return
		}
		handleProxy(accepted, proxyEndpoint{host: "127.0.0.1", port: targetListener.Addr().(*net.TCPAddr).Port})
		frontendDone <- nil
	}()
	frontClient, err := net.DialTCP("tcp4", nil, frontend.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer frontClient.Close()
	if _, err := frontClient.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(frontClient, buf); err != nil || string(buf) != "pong" {
		t.Fatalf("reply = %q, %v", buf, err)
	}
	if err := <-targetDone; err != nil {
		t.Fatal(err)
	}
	_ = frontClient.Close()
	select {
	case err := <-frontendDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("proxy handler did not finish")
	}
}
