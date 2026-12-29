package gate

import (
	"context"
	"net"
	"slices"
	"testing"
	"time"
	"wscompute/mux"
	"wscompute/proto"
)

func TestAsyncPortRetirement(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	e := newPortEpoch(a)
	go e.read()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	b.SetDeadline(time.Now().Add(3 * time.Second))
	done := make(chan error, 1)
	go func() {
		for i := uint32(1); i <= 5; i += 2 {
			f, err := mux.ReadFrame(b)
			if err != nil || f.Stream != i || f.Kind != mux.Open {
				done <- mux.ErrProtocol
				return
			}
			if i == 3 {
				if err = mux.WriteFrame(b, mux.Frame{Stream: 1, Kind: mux.Reset}); err != nil {
					done <- err
					return
				}
			}
			if err = mux.WriteFrame(b, mux.Frame{Stream: i, Kind: mux.Accepted}); err != nil {
				done <- err
				return
			}
		}
		done <- mux.WriteFrame(b, mux.Frame{Stream: 3, Kind: mux.Fin})
	}()
	for i, port := range []int{8000, 9000, 8000} {
		got, err := e.apply(ctx, proto.VMPortRequest{Op: "open", Port: port})
		if err != "" || !slices.Equal(got.Ports, [][]int{{8000}, {9000}, {8000, 9000}}[i]) {
			t.Fatal(i, got, err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for {
		got, err := e.apply(ctx, proto.VMPortRequest{Op: "list"})
		if err != "" || ctx.Err() != nil {
			t.Fatal(got, err, ctx.Err())
		}
		if slices.Equal(got.Ports, []int{8000}) {
			break
		}
		time.Sleep(time.Millisecond)
	}
}
