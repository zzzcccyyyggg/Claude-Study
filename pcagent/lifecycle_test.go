package pcagent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"testing"
	"testing/synctest"
	"time"
	"wscompute/mux"
	"wscompute/proto"
)

func agentHandshake(t *testing.T, peer net.Conn) {
	t.Helper()
	q, err := proto.ReadMsg(peer)
	if err != nil || q.T != "stream.pc" || q.ID != 1 {
		t.Error(q, err)
		return
	}
	resp, _ := proto.NewMsg("reply", q.ID, struct{}{})
	if err = proto.WriteMsg(peer, resp); err != nil {
		t.Error(err)
	}
}
func agentReply(t *testing.T, peer net.Conn, id uint32, kind byte, reason string) {
	t.Helper()
	f, e := mux.ReadFrame(peer)
	if e != nil || f.Kind != kind || f.Stream != id || string(f.Data) != reason {
		t.Fatalf("got %+v (%v), want %d/%d/%q", f, e, id, kind, reason)
	}
}
func agentOpen(t *testing.T, peer net.Conn, id uint32, target string, reason string) {
	t.Helper()
	if e := mux.WriteFrame(peer, mux.Frame{Kind: mux.Open, Stream: id, Data: []byte(target)}); e != nil {
		t.Fatal(e)
	}
	kind := mux.Accepted
	if reason != "" {
		kind = mux.Refused
	}
	agentReply(t, peer, id, kind, reason)
}

func TestListenerHoldsProcessAcrossIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		a, b := net.Pipe()
		defer b.Close()
		done := make(chan error, 1)
		go func() {
			done <- run(ctx, "offline", 1, IdleTimeout, func(context.Context, string, uint32) (net.Conn, error) { return a, nil })
		}()
		agentHandshake(t, b)
		agentOpen(t, b, 1, "listen:8080", "")
		time.Sleep(2 * IdleTimeout)
		if err := mux.WriteFrame(b, mux.Frame{Kind: mux.Fin, Stream: 1}); err != nil {
			t.Fatal(err)
		}
		agentReply(t, b, 1, mux.Fin, "")
		synctest.Wait()
		time.Sleep(IdleTimeout - time.Second)
		select {
		case e := <-done:
			t.Fatalf("early stop %v", e)
		default:
		}
		time.Sleep(2 * time.Second)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}
func TestReservationExpiresDuringPartialFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		defer b.Close()
		done := make(chan error, 1)
		load := new(activity)
		go func() { done <- serveWorkspace(a, load, PortIdleTimeout) }()
		agentOpen(t, b, 1, "listen:8081", "")
		time.Sleep(time.Hour)
		agentOpen(t, b, 3, "listen:8082", "")
		var buf bytes.Buffer
		if e := mux.WriteFrame(&buf, mux.Frame{Kind: mux.Open, Stream: 5, Data: []byte("listen:8081")}); e != nil {
			t.Fatal(e)
		}
		if _, e := b.Write(buf.Next(3)); e != nil {
			t.Fatal(e)
		}
		time.Sleep(PortIdleTimeout - time.Hour)
		agentReply(t, b, 1, mux.Reset, "")
		if _, e := io.Copy(b, &buf); e != nil {
			t.Fatal(e)
		}
		agentReply(t, b, 5, mux.Accepted, "")
		agentOpen(t, b, 7, "listen:8082", "port_busy")
		// A delayed close racing expiry cannot close a reused port number.
		if e := mux.WriteFrame(b, mux.Frame{Kind: mux.Fin, Stream: 1}); e != nil {
			t.Fatal(e)
		}
		agentOpen(t, b, 9, "listen:8081", "port_busy")
		time.Sleep(time.Hour)
		agentReply(t, b, 3, mux.Reset, "")
		if e := mux.WriteFrame(b, mux.Frame{Kind: mux.Reset, Stream: 5}); e != nil {
			t.Fatal(e)
		}
		agentOpen(t, b, 11, "listen:8081", "")
		b.Close()
		if err := <-done; !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
		if load.users != 0 {
			t.Fatal("leaked holds", load.users)
		}
	})
}
func TestListenerBadDataDoesNotEndOtherStreams(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		defer b.Close()
		load := new(activity)
		done := make(chan error, 1)
		go func() { done <- serveWorkspace(a, load, PortIdleTimeout) }()
		agentOpen(t, b, 1, "listen:5555", "")
		agentOpen(t, b, 3, "listen:5556", "")
		if e := mux.WriteFrame(b, mux.Frame{Kind: mux.Data, Stream: 1, Data: []byte("unexpected")}); e != nil {
			t.Fatal(e)
		}
		agentReply(t, b, 1, mux.Reset, "")
		agentOpen(t, b, 5, "listen:5555", "")
		agentOpen(t, b, 7, "listen:5556", "port_busy")
		if e := mux.WriteFrame(b, mux.Frame{Kind: mux.Reset, Stream: 9}); e != nil {
			t.Fatal(e)
		}
		if err := <-done; !errors.Is(err, mux.ErrProtocol) {
			t.Fatal(err)
		}
		if load.users != 0 {
			t.Fatal("leaked holds", load.users)
		}
	})
}
func TestHandshakeAloneDoesNotPostponeIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		var count int
		start := time.Now()
		err := run(ctx, "offline", 1, 3500*time.Millisecond, func(context.Context, string, uint32) (net.Conn, error) {
			count++
			a, b := net.Pipe()
			go func() { defer b.Close(); agentHandshake(t, b); synctest.Wait() }()
			return a, nil
		})
		if err != nil || count != 4 || time.Since(start) != 3500*time.Millisecond {
			t.Fatal(err, count, time.Since(start))
		}
	})
}
func TestRetryCapAndSuccessfulReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var times []int
		start := time.Now()
		err := run(t.Context(), "offline", 1, 0, func(context.Context, string, uint32) (net.Conn, error) {
			times = append(times, int(time.Since(start)/time.Second))
			switch len(times) {
			case 1, 9:
				a, b := net.Pipe()
				go func() { defer b.Close(); agentHandshake(t, b); synctest.Wait() }()
				return a, nil
			case 10:
				return nil, ErrRefused
			default:
				return nil, ErrNotReady
			}
		})
		if !errors.Is(err, ErrRefused) || !slices.Equal(times, []int{0, 1, 3, 7, 15, 31, 61, 91, 121, 122}) {
			t.Fatal(times, err)
		}
	})
}
func TestBlockedHandshakeAndReplyCancellation(t *testing.T) {
	for _, handshake := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a, b := net.Pipe()
			defer b.Close()
			done := make(chan error, 1)
			go func() {
				done <- run(ctx, "offline", 1, 0, func(context.Context, string, uint32) (net.Conn, error) { return a, nil })
			}()
			if handshake {
				if _, e := proto.ReadMsg(b); e != nil {
					t.Fatal(e)
				}
			} else {
				agentHandshake(t, b)
				if e := mux.WriteFrame(b, mux.Frame{Kind: mux.Open, Stream: 1, Data: []byte("listen:8888")}); e != nil {
					t.Fatal(e)
				}
			}
			synctest.Wait()
			now := time.Now()
			cancel()
			if err := <-done; err != nil || time.Since(now) != 0 {
				t.Fatal("cancellation blocked", err, time.Since(now))
			}
		})
	}
}
