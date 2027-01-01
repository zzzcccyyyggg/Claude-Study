package pcagent

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
	"wscompute/mux"
	"wscompute/proto"
)

func TestStreamHandshake(t *testing.T) {
	for _, trial := range []struct {
		kind string
		id   uint64
		body any
		want error
	}{
		{"reply", 1, struct{}{}, nil},
		{"reply", 1, map[string]int{"extra": 1}, ErrRefused},
		{"reply", 1, []any{}, ErrRefused},
		{"reply", 1, nil, ErrRefused},
		{"reply", 2, struct{}{}, ErrRefused},
		{"error", 1, proto.ErrorBody{Code: "disabled"}, ErrRefused},
		{"error", 1, proto.ErrorBody{Code: "offline"}, ErrNotReady},
		{"error", 1, proto.ErrorBody{Code: "expired"}, ErrNotReady},
		{"error", 1, proto.ErrorBody{Code: "busy"}, ErrNotReady},
	} {
		a, b := net.Pipe()
		done := make(chan error, 1)
		go func() { defer a.Close(); done <- streamHandshake(a) }()
		b.SetDeadline(time.Now().Add(2 * time.Second))
		req, err := proto.ReadMsg(b)
		if err != nil || req.T != "stream.pc" || req.ID != 1 || string(req.Body) != "{}" {
			t.Fatal(req, err)
		}
		r, _ := proto.NewMsg(trial.kind, trial.id, trial.body)
		if err = proto.WriteMsg(b, r); err != nil {
			t.Fatal(err)
		}
		if err = <-done; !errors.Is(err, trial.want) {
			t.Fatal(trial, err)
		}
		b.Close()
	}
}

func TestRunWithDialNilContextPropagatesDialError(t *testing.T) {
	want := errors.New("dial failed")
	var sawContext bool
	err := RunWithDial(nil, "local", 123, func(ctx context.Context, _ string, _ uint32) (net.Conn, error) {
		sawContext = ctx != nil
		return nil, want
	})
	if !sawContext {
		t.Fatal("injected dial received a nil context")
	}
	if !errors.Is(err, want) {
		t.Fatalf("RunWithDial error = %v, want %v", err, want)
	}
}

func TestAgentConnectionCleanup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := net.Pipe()
	defer b.Close()
	b.SetDeadline(time.Now().Add(2 * time.Second))
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, "local", 123, 0, func(context.Context, string, uint32) (net.Conn, error) { return a, nil })
	}()
	if _, err := proto.ReadMsg(b); err != nil {
		t.Fatal(err)
	}
	r, _ := proto.NewMsg("reply", 1, struct{}{})
	if err := proto.WriteMsg(b, r); err != nil {
		t.Fatal(err)
	}
	if err := mux.WriteFrame(b, mux.Frame{Kind: mux.Open, Stream: 1, Data: []byte("disabled")}); err != nil {
		t.Fatal(err)
	}
	if f, err := mux.ReadFrame(b); err != nil || f.Kind != mux.Refused || f.Stream != 1 {
		t.Fatal(f, err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("agent remained connected")
	}
}
