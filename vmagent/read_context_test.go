package vmagent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
)

type cancelAfterRead struct {
	cancel context.CancelFunc
	done   bool
}

func (r *cancelAfterRead) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	n := copy(p, bytes.Repeat([]byte{'x'}, len(p)))
	r.cancel()
	return n, nil
}

func TestReadContextLimitedStopsBetweenReads(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	r := &cancelAfterRead{cancel: cancel}
	b, err := readContextLimited(ctx, r, 1<<20)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("read error = %v", err)
	}
	if len(b) != 64<<10 {
		t.Fatalf("partial read length = %d", len(b))
	}
}

func TestReadContextLimitedKeepsBoundedReadContract(t *testing.T) {
	b, err := readContextLimited(t.Context(), bytes.NewReader([]byte("abc")), 2)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "abc" {
		t.Fatalf("bounded read = %q", b)
	}
}
