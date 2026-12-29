package vmagent

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
	"wscompute/vmproto"
)

func TestRotationAndFollow(t *testing.T) {
	h, err := NewOutputHistory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err = h.Start("vm-1", 4); err != nil {
		t.Fatal(err)
	}
	done := make(chan vmproto.ExecOutput, 1)
	go func() {
		o, _ := h.Read(context.Background(), vmproto.ExecRead{ID: "vm-1", WaitMs: 1000})
		done <- o
	}()
	if err = h.Append("vm-1", []byte("abc")); err != nil {
		t.Fatal(err)
	}
	select {
	case data := <-done:
		if string(data.Data) != "abc" || data.Done {
			t.Fatal(data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stalled")
	}
	if err = h.Append("vm-1", []byte("defghijk")); err != nil {
		t.Fatal(err)
	}
	if err = h.Finish(vmproto.ExecExit{ID: "vm-1", Code: 5}); err != nil {
		t.Fatal(err)
	}
	q := vmproto.ExecRead{ID: "vm-1"}
	first, e := h.Read(t.Context(), q)
	if e != nil || string(first.Data) != "efgh" || first.Offset != 4 || first.Next != 8 || first.Done {
		t.Fatal(first, e)
	}
	q.Offset = first.Next
	second, e := h.Read(t.Context(), q)
	if e != nil || string(second.Data) != "ijk" || !second.Done || second.Exit.Code != 5 {
		t.Fatal(second, e)
	}
	if h.Append("vm-1", []byte{1}) == nil {
		t.Fatal("write after exit")
	}
}
func TestEvictFinished(t *testing.T) {
	h, err := NewOutputHistory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	for i := 0; i < 65; i++ {
		id := fmt.Sprintf("vm-%d", i)
		if err = h.Start(id, 32); err != nil {
			t.Fatal(err)
		}
		if err = h.Finish(vmproto.ExecExit{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	if len(h.agent.finished) != 64 {
		t.Fatal(len(h.agent.finished))
	}
	var e *vmproto.Error
	if _, err = h.Read(t.Context(), vmproto.ExecRead{ID: "vm-0"}); !errors.As(err, &e) || e.Code != "not_found" {
		t.Fatal(err)
	}
	if msg, err := h.Read(t.Context(), vmproto.ExecRead{ID: "vm-1"}); err != nil || !msg.Done {
		t.Fatal(msg, err)
	}
}
func TestOutputCancellation(t *testing.T) {
	h, e := NewOutputHistory(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	if e = h.Start("vm-a", 128); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = h.Read(ctx, vmproto.ExecRead{ID: "vm-a", WaitMs: 100}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
