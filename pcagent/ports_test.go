package pcagent

import (
	"net"
	"strconv"
	"testing"
	"testing/synctest"
	"time"
	"wscompute/mux"
	"wscompute/proto"
)

func TestLocalPortPipe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, stopped := NewLocalPortPipe()
		defer conn.Close()
		agentOpen(t, conn, 1, "listen:8421", "")
		if err := mux.WriteFrame(conn, mux.Frame{Kind: mux.Data, Stream: 1, Data: []byte("unused")}); err != nil {
			t.Fatal(err)
		}
		agentReply(t, conn, 1, mux.Reset, "")
		agentOpen(t, conn, 3, "listen:8421", "")
		time.Sleep(PortIdleTimeout)
		agentReply(t, conn, 3, mux.Reset, "")
		agentOpen(t, conn, 5, "listen:8421", "")
		conn.Close()
		<-stopped
	})
}

func TestOfflinePortLifecycle(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	b.SetDeadline(time.Now().Add(5 * time.Second))
	done := make(chan error, 1)
	go func() { defer a.Close(); done <- serveWorkspace(a, new(activity), PortIdleTimeout) }()
	exchange := func(in mux.Frame, kind byte, reason string) {
		t.Helper()
		if e := mux.WriteFrame(b, in); e != nil {
			t.Fatal(e)
		}
		got, e := mux.ReadFrame(b)
		if e != nil || got.Stream != in.Stream || got.Kind != kind || string(got.Data) != reason {
			t.Fatal(got, e)
		}
	}
	for i := 0; i < 8; i++ {
		exchange(mux.Frame{Kind: mux.Open, Stream: uint32(2*i + 1), Data: []byte("listen:" + strconv.Itoa(100+i))}, mux.Accepted, "")
	}
	exchange(mux.Frame{Kind: mux.Open, Stream: 17, Data: []byte("listen:100")}, mux.Refused, "port_limit")
	exchange(mux.Frame{Kind: mux.Open, Stream: 19, Data: []byte("listen:200")}, mux.Refused, "port_limit")
	exchange(mux.Frame{Kind: mux.Fin, Stream: 1}, mux.Fin, "")
	exchange(mux.Frame{Kind: mux.Open, Stream: 21, Data: []byte("listen:200")}, mux.Accepted, "")
	exchange(mux.Frame{Kind: mux.Open, Stream: 23, Data: []byte("listen:0080")}, mux.Refused, "offline")
	if e := mux.WriteFrame(b, mux.Frame{Kind: mux.Fin}); e != nil {
		t.Fatal(e)
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}
func TestParseListenTarget(t *testing.T) {
	for _, v := range []string{"", "listen:", "listen:0", "listen:01", "listen:+1", "listen:65536", "listen:-1", "listen:80/", "other:80", "listen:80\x00"} {
		if _, ok := proto.ParseListenTarget(v); ok {
			t.Fatal(v)
		}
	}
	for _, n := range []int{1, 80, 65535} {
		if v, ok := proto.ParseListenTarget("listen:" + strconv.Itoa(n)); !ok || v != n {
			t.Fatal(v)
		}
	}
}
