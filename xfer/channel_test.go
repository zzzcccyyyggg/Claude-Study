package xfer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func permit() error { return nil }

func TestChannelDirectionAndOwnership(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	clock := time.Unix(1234, 56)
	s := NewServer(func() time.Time { return clock })
	c := s.Client(permit)
	name := "写入 100% +~.txt"
	original := bytes.Repeat([]byte{0, 1, 10, 13, 255}, ChunkSize)
	data := slices.Clone(original)
	if got, err := c.Put(ctx, name, data); err != nil || got != "stored" {
		t.Fatal(got, err)
	}
	data[0]++
	got, err := s.Input(name)
	if err != nil || !bytes.Equal(got, original) {
		t.Fatal("upload mismatch", err)
	}
	got[0]++
	if _, err := c.Get(ctx, name); err != ErrNotFound {
		t.Fatal("input leaked to download", err)
	}
	clock = clock.Add(time.Hour)
	if result, err := c.Put(ctx, name, original); err != nil || result != "exists-same" {
		t.Fatal(result, err)
	}
	if result, err := c.Put(ctx, name, data); err != ErrExistsDifferent || result != "" {
		t.Fatal(result, err)
	}
	items, err := c.List(ctx, "in")
	if err != nil || !slices.Equal(items, []Item{{name, int64(len(original)), time.Unix(1234, 56).UnixNano()}}) {
		t.Fatal(items, err)
	}
	if err := s.Publish(name, data); err != nil {
		t.Fatal(err)
	}
	snapshot := slices.Clone(data)
	data[2]++
	for i := 0; i < 2; i++ {
		downloaded, err := c.Get(ctx, name)
		if err != nil || !bytes.Equal(downloaded, snapshot) {
			t.Fatal("bad output", err)
		}
		downloaded[0]++
	}
	if got, err := s.Input(name); err != nil || !bytes.Equal(original, got) {
		t.Fatal("input changed", err)
	}
	if items, err := c.List(ctx, "out"); err != nil || len(items) != 1 || items[0].MTimeNS != clock.UnixNano() {
		t.Fatal(items, err)
	}
	if err := s.Publish(name, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Get(ctx, name); err != nil || len(got) != 0 {
		t.Fatal("empty output", err)
	}
	if result, err := c.Put(ctx, "empty", nil); err != nil || result != "stored" {
		t.Fatal(result, err)
	}
	if _, err := NewServer(nil).Client(permit).Get(ctx, name); err != ErrNotFound {
		t.Fatal("workspace leak", err)
	}
}

func TestChannelAuthorizationAndCancellation(t *testing.T) {
	s := NewServer(nil)
	if err := s.Publish("result", []byte("synthetic")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Client(nil).Get(t.Context(), "result"); err != ErrNotConfigured {
		t.Fatal(err)
	}
	denied := func() error { return errors.New("internal detail") }
	blocked := s.Client(denied)
	if _, err := blocked.List(t.Context(), "in"); err != ErrUnreachable {
		t.Fatal(err)
	}
	if _, err := blocked.Put(t.Context(), "secret", []byte("hidden")); err != ErrUnreachable {
		t.Fatal(err)
	}
	if _, err := blocked.Sweep(t.Context(), 1); err != ErrUnreachable {
		t.Fatal(err)
	}
	if _, err := blocked.Get(t.Context(), "result"); err != ErrUnreachable {
		t.Fatal(err)
	}
	once := func() *Client {
		calls := 0
		return s.Client(func() error {
			calls++
			if calls == 1 {
				return nil
			}
			return denied()
		})
	}
	if data, err := once().Get(t.Context(), "result"); data != nil || err != ErrUnreachable {
		t.Fatal(data, err)
	}
	if _, err := once().Put(t.Context(), "upload", []byte("hidden")); err != ErrUnreachable || len(s.in) != 0 {
		t.Fatal(err, len(s.in))
	}
	expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Hour))
	defer cancel()
	if _, err := s.Client(permit).Get(expired, "result"); err != ErrTimeout {
		t.Fatal(err)
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if _, err := s.Client(permit).Put(stopped, "x", nil); err != ErrUnreachable || len(s.in) != 0 {
		t.Fatal(err)
	}
}

func TestSweepCutoffs(t *testing.T) {
	clock := time.Unix(1700000000, 0)
	s := NewServer(func() time.Time { return clock })
	c := s.Client(permit)
	if _, err := c.Put(t.Context(), "old", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Publish("out", nil); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(24 * time.Hour)
	s.in[tempPrefix+"sample"] = file{modified: clock.Add(-time.Hour)}
	s.in[".unrelated"] = file{modified: clock.Add(-72 * time.Hour)}
	if items, err := c.List(t.Context(), "in"); err != nil || len(items) != 1 || items[0].Name != "old" {
		t.Fatal(items, err)
	}
	for _, days := range []int{-1, 0, 3651} {
		if _, err := c.Sweep(t.Context(), days); err != ErrBadRequest {
			t.Fatal(days, err)
		}
	}
	if n, err := c.Sweep(t.Context(), 1); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	clock = clock.Add(time.Nanosecond)
	if n, err := c.Sweep(t.Context(), 1); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if _, err := s.Input("old"); err != ErrNotFound {
		t.Fatal(err)
	}
	if len(s.in) != 1 || len(s.out) != 1 {
		t.Fatal("sweep affected other entries")
	}
	if n, err := c.Sweep(t.Context(), 3650); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestCancelBeforeCommit(t *testing.T) {
	s := NewServer(nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	checks := 0
	c := s.Client(func() error {
		checks++
		if checks == 2 {
			cancel()
		}
		return nil
	})
	if _, err := c.Put(ctx, "cancel", make([]byte, ChunkSize+1)); err != ErrUnreachable {
		t.Fatal(err)
	}
	if len(s.in) != 0 || checks != 2 {
		t.Fatal("canceled upload retained", len(s.in), checks)
	}
}

func TestQuotaAndList(t *testing.T) {
	s := NewServer(nil)
	c := s.Client(permit)
	if _, err := c.List(t.Context(), "other"); err != ErrBadRequest {
		t.Fatal(err)
	}
	if items, err := c.List(t.Context(), "in"); err != nil || len(items) != 0 {
		t.Fatal(err)
	}
	// Reserve all but one byte without allocating a large synthetic file.
	s.in[tempPrefix+"reserved"] = file{reserved: MaxDirectorySize - 1}
	if _, err := c.Put(t.Context(), "x", []byte("xx")); err != ErrFull {
		t.Fatal(err)
	}
	if _, err := c.Put(t.Context(), "x", []byte("x")); err != nil {
		t.Fatal(err)
	}
	for i := MaxFiles - 3; i >= 0; i-- {
		s.in[fmt.Sprintf("a%03d", i)] = file{}
	}
	if _, err := c.Put(t.Context(), "another", nil); err != ErrFull {
		t.Fatal(err)
	}
	if got, err := c.Put(t.Context(), "x", []byte("x")); got != "exists-same" || err != nil {
		t.Fatal(got, err)
	}
	items, err := c.List(t.Context(), "in")
	if err != nil || len(items) != ListLimit || items[0].Name != "a000" || items[ListLimit-1].Name != "a199" {
		t.Fatal(len(items), err)
	}
	if s.list("in")["truncated"] != true {
		t.Fatal("missing truncation flag")
	}
	oversized := make([]byte, MaxFileSize+1)
	if err := s.Publish("large", oversized); err != ErrTooBig {
		t.Fatal(err)
	}
	if _, err := c.Put(t.Context(), "large", oversized); err != ErrTooBig {
		t.Fatal(err)
	}
	s.out["large"] = file{bytes: oversized}
	if _, err := c.Get(t.Context(), "large"); err != ErrTooBig {
		t.Fatal(err)
	}
}

func TestConcurrentNoOverwrite(t *testing.T) {
	s := NewServer(nil)
	c := s.Client(permit)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	type outcome struct {
		word  string
		err   error
		value string
	}
	results := make(chan outcome, 12)
	var wg sync.WaitGroup
	for i := range cap(results) {
		value := strings.Repeat(fmt.Sprint(i%2), ChunkSize+1)
		wg.Go(func() {
			got, err := c.Put(ctx, "shared", []byte(value))
			results <- outcome{got, err, value}
		})
	}
	wg.Wait()
	close(results)
	winner, err := s.Input("shared")
	if err != nil || len(s.in) != 1 {
		t.Fatal(err)
	}
	stored := 0
	for r := range results {
		if r.value != string(winner) {
			if r.err != ErrExistsDifferent {
				t.Fatal(r.word, r.err)
			}
		} else if r.err != nil {
			t.Fatal(r.err)
		} else if r.word == "stored" {
			stored++
		} else if r.word != "exists-same" {
			t.Fatal(r.word)
		}
	}
	if stored != 1 {
		t.Fatal("expected one commit", stored)
	}
}
