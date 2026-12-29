package xfer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestVerifiedSnapshots(t *testing.T) {
	when := time.Unix(1700000000, 241)
	s := NewServer(func() time.Time { return when })
	client := s.Client(permit)
	payload := []byte("one")
	if err := s.Publish("f", payload); err != nil {
		t.Fatal(err)
	}
	view, err := client.ListPage(t.Context(), "out")
	if err != nil || view.Truncated || len(view.Items) != 1 {
		t.Fatal(view, err)
	}
	item := view.Items[0]
	sum := digest(payload)
	got, err := client.GetVerified(t.Context(), item, sum)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("verified: %v", err)
	}
	for _, tc := range []struct {
		item Item
		hash string
		want Error
	}{
		{Item{"x/y", 0, 0}, sum, ErrBadName},
		{Item{"f", -1, 0}, sum, ErrBadSize},
		{Item{"f", MaxFileSize + 1, 0}, sum, ErrTooBig},
		{item, "bad", ErrBadHash},
		{item, digest(nil), ErrBadReply},
		{Item{"f", item.Size, item.MTimeNS + 1}, sum, ErrBadReply},
		{Item{"f", item.Size + 1, item.MTimeNS}, sum, ErrBadReply},
	} {
		if b, err := client.GetVerified(t.Context(), tc.item, tc.hash); b != nil || err != tc.want {
			t.Fatalf("unexpected release or error: %v", err)
		}
	}
	calls := 0
	replacing := s.Client(func() error {
		calls++
		if calls == 2 {
			when = when.Add(time.Nanosecond)
			return s.Publish("f", payload)
		}
		return nil
	})
	if b, err := replacing.GetVerified(t.Context(), item, sum); b != nil || err != ErrBadReply {
		t.Fatal("changed during get", err)
	}
	item.MTimeNS++
	for n := range ListLimit {
		if err := s.Publish(fmt.Sprintf("a%03d", n), nil); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := client.ListPage(t.Context(), "out"); err != nil || !p.Truncated || len(p.Items) != ListLimit {
		t.Fatal("lost truncation", err)
	}
	if b, err := client.GetVerified(t.Context(), item, sum); b != nil || err != ErrUnavailable {
		t.Fatal("metadata no longer visible", err)
	}
}

func TestBatchPartialAndLostReply(t *testing.T) {
	s := NewServer(nil)
	ctx := t.Context()
	chunks := bytes.Repeat([]byte{1}, 2*ChunkSize+1)
	uploads := []Upload{{"a", chunks}, {"b", nil}, {"c", chunks}}
	n := 0
	c := s.Client(func() error {
		n++
		if n == 4 {
			return errors.New("withdrawn")
		}
		return nil
	})
	got, err := c.PutBatch(ctx, uploads)
	if err != ErrUnreachable || !slices.Equal(got, []string{"stored"}) || len(s.in) != 1 {
		t.Fatal(got, err, len(s.in))
	}
	// Commit happened but the return pipe failed before acknowledgement.
	r, w := io.Pipe()
	r.Close()
	defer w.Close()
	s.serve(ctx, permit, "put b 0 "+digest(nil), bytes.NewReader(nil), w)
	if _, err := s.Input("b"); err != nil {
		t.Fatal(err)
	}
	got, err = c.PutBatch(ctx, uploads[len(got):])
	if err != nil || !slices.Equal(got, []string{"exists-same", "stored"}) {
		t.Fatal(got, err)
	}
	uploads[1].Data = []byte("different")
	if got, err := c.PutBatch(ctx, uploads); !slices.Equal(got, []string{"exists-same"}) || err != ErrExistsDifferent {
		t.Fatal(got, err)
	}
}

type interruptedReader struct{ err error }

func (r interruptedReader) Read([]byte) (int, error) { return 0, r.err }

func TestInterruptAndRetry(t *testing.T) {
	s := NewServer(nil)
	ctx := t.Context()
	payload := bytes.Repeat([]byte("a"), ChunkSize+1)
	request := fmt.Sprintf("put x %d %s", len(payload), digest(payload))
	for _, tc := range []struct {
		cause error
		want  Error
	}{
		{io.EOF, ErrBadSize}, {io.ErrUnexpectedEOF, ErrBadSize},
		{context.DeadlineExceeded, ErrTimeout}, {errors.New("sample fault"), ErrUnavailable},
	} {
		var out bytes.Buffer
		in := io.MultiReader(bytes.NewReader(payload[:ChunkSize]), interruptedReader{tc.cause})
		s.serve(ctx, permit, request, in, &out)
		if _, _, err := readReply(&out, false); err != tc.want || len(s.in) != 0 {
			t.Fatal(err, len(s.in))
		}
	}
	// A writer has supplied one complete chunk, then stays silent.
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	interrupted, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.serve(interrupted, permit, request, r, io.Discard)
	}()
	if _, err := w.Write(payload[:ChunkSize]); err != nil {
		t.Fatal(err)
	}
	if items, err := s.Client(permit).List(ctx, "in"); err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
	stop()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("stalled input did not unblock")
	}
	if len(s.in) != 0 {
		t.Fatal("reservation leak")
	}
	if got, err := s.Client(permit).Put(ctx, "x", payload); err != nil || got != "stored" {
		t.Fatal(got, err)
	}
}

func TestStalledDownload(t *testing.T) {
	s := NewServer(nil)
	data := bytes.Repeat([]byte("abc"), ChunkSize)
	if err := s.Publish("item", data); err != nil {
		t.Fatal(err)
	}
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.serve(ctx, permit, "get item", nil, w)
	}()
	// Stop reading after the JSON frame.
	var head [512]byte
	if n, err := r.Read(head[:]); err != nil || n == 0 || head[n-1] != '\n' {
		t.Fatal(n, err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("stalled download")
	}
	if got, err := s.Client(permit).Get(t.Context(), "item"); err != nil || !bytes.Equal(got, data) {
		t.Fatal(err)
	}
}

func TestRevocationBeforeDisclosure(t *testing.T) {
	s := NewServer(nil)
	if err := s.Publish("private", []byte("contents")); err != nil {
		t.Fatal(err)
	}
	for _, cancelOnly := range []bool{false, true} {
		for _, listing := range []bool{false, true} {
			ctx, cancel := context.WithCancel(t.Context())
			calls := 0
			c := s.Client(func() error {
				calls++
				if calls == 2 {
					if cancelOnly {
						cancel()
					} else {
						return errors.New("revoked")
					}
				}
				return nil
			})
			if listing {
				if p, err := c.ListPage(ctx, "out"); err != ErrUnreachable || p.Items != nil {
					t.Fatal(err)
				}
			} else if b, err := c.Get(ctx, "private"); err != ErrUnreachable || b != nil {
				t.Fatal(err)
			}
			cancel()
		}
	}
}

func TestBoundedAudit(t *testing.T) {
	s := NewServer(func() time.Time { return time.Unix(0, 0).UTC() })
	ctx := t.Context()
	c := s.Client(permit)
	c.Put(ctx, "private", []byte("secret"))
	c.Put(ctx, "private", []byte("secret"))
	c.Put(ctx, "private", []byte("different"))
	c.Get(ctx, "private")
	s.serve(ctx, permit, "hidden name", nil, io.Discard)
	s.serve(ctx, permit, "put private2 9 "+digest(nil), bytes.NewReader(nil), io.Discard)
	s.Client(func() error { return errors.New("private") }).Get(ctx, "private")
	current, previous := s.AuditLog()
	want := []string{"put ok 6", "put ok 6", "put exists-different 9", "get not-found 0", "? bad-request 0", "put bad-size 0"}
	if previous != nil || string(current) != "1970-01-01T00:00:00 "+strings.Join(want, "\n1970-01-01T00:00:00 ")+"\n" {
		t.Fatal(string(current))
	}
	current[0] = '?'
	if fresh, _ := s.AuditLog(); fresh[0] == '?' {
		t.Fatal("alias")
	}
	s.audit.current = make([]byte, logLimit)
	c.List(ctx, "in")
	if len(s.audit.current) <= logLimit || s.audit.previous != nil {
		t.Fatal("early rotation")
	}
	c.List(ctx, "out")
	if len(s.audit.previous) <= logLimit || string(s.audit.current) != "1970-01-01T00:00:00 ls ok 0\n" {
		t.Fatal("rotation")
	}
}
