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
	"testing/iotest"
	"time"
)

func transferReply(wire string) *Client {
	return &Client{grant: permit, exchange: func(_ context.Context, _ string, _ []byte, download bool, _ func() error) (fields, []byte, error) {
		return readReply(iotest.OneByteReader(strings.NewReader(wire)), download)
	}}
}

func TestTransferClientListing(t *testing.T) {
	const rows = `{"ok":true,"items":[{"name":"乙","size":2,"mtime_ns":123,"extra":1},null,
	{"name":"skip","size":true,"mtime_ns":123},{"name":"skip","size":1,"mtime_ns":2.0},
	{"name":"甲","size":0,"mtime_ns":-4},{"name":"甲","size":1,"mtime_ns":3}]`
	want := []Item{{"乙", 2, 123}, {"甲", 0, -4}, {"甲", 1, 3}}
	for _, suffix := range []string{"}", `,"truncated":null}`, `,"truncated":0}`, `,"truncated":"false"}`, `,"truncated":true}`, `,"truncated":false}`} {
		c := transferReply(strings.NewReplacer("\n", "", "\t", "").Replace(rows) + suffix + "\nignored")
		got, err := c.List(t.Context(), "out")
		if err != nil || !slices.Equal(got, want) {
			t.Fatal("legacy listing did not preserve valid rows and order", got, err)
		}
		p, err := c.ListPage(t.Context(), "out")
		if suffix == `,"truncated":true}` || suffix == `,"truncated":false}` {
			if err != nil || !slices.Equal(p.Items, want) || p.Truncated != strings.Contains(suffix, "true") {
				t.Fatal("page flag", p, err)
			}
		} else if err != ErrBadReply || p.Items != nil {
			t.Fatal("completeness was guessed from an invalid flag")
		}
	}
	for _, items := range []string{"null", "false", "{}", `["x"` + strings.Repeat(",0", ListLimit) + "]"} {
		c := transferReply(`{"ok":true,"items":` + items + "}")
		if list, err := c.List(t.Context(), "in"); err != ErrBadReply || list != nil {
			t.Fatal("bad items accepted", err)
		}
	}
}

func TestTransferClientRequests(t *testing.T) {
	const name = "甲 %+~.txt"
	const encoded = "%E7%94%B2%20%25%2B~.txt"
	content := []byte{'a', '\n', 0, 0xff}
	n := 0
	started := time.Now()
	c := &Client{grant: permit, exchange: func(ctx context.Context, cmd string, data []byte, download bool, grant func() error) (fields, []byte, error) {
		d, ok := ctx.Deadline()
		if !ok || time.Until(d) > 120*time.Second || d.Before(started.Add(120*time.Second)) || grant() != nil {
			t.Fatal("missing grant or request timeout")
		}
		want := []string{"put " + encoded + " 4 " + digest(content), "get " + encoded, "ls in", "sweep 7"}
		if n >= len(want) || cmd != want[n] || download != (n == 1) ||
			n == 0 && !bytes.Equal(data, content) || n != 0 && len(data) != 0 {
			t.Fatal("wrong request", n)
		}
		replies := []string{`{"ok":true,"result":"exists-same"}`,
			fmt.Sprintf(`{"ok":true,"size":4,"sha256":"%s"}`, digest(content)) + "\n" + string(content),
			`{"ok":true,"items":[]}`, `{"ok":true,"removed":3}`}
		n++
		return readReply(iotest.OneByteReader(strings.NewReader(replies[n-1])), download)
	}}
	if result, err := c.Put(t.Context(), name, content); err != nil || result != "exists-same" {
		t.Fatal(result, err)
	}
	if got, err := c.Get(t.Context(), name); err != nil || !bytes.Equal(got, content) {
		t.Fatal("bad download", err)
	}
	if list, err := c.List(t.Context(), "in"); err != nil || list == nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	if count, err := c.Sweep(t.Context(), 7); err != nil || count != 3 || n != 4 {
		t.Fatal(count, err)
	}
}

func TestTransferClientReadFailure(t *testing.T) {
	const header = `{"ok":true,"result":"stored"}`
	for _, tc := range []struct {
		cause error
		want  Error
	}{
		{context.DeadlineExceeded, ErrTimeout}, {ErrTimeout, ErrTimeout},
		{errors.New("internal"), ErrUnreachable},
	} {
		broken := io.MultiReader(strings.NewReader(header), iotest.ErrReader(tc.cause))
		if h, b, err := readReply(broken, false); err != tc.want || h != nil || b != nil {
			t.Fatal("incomplete header acknowledged", err)
		}
		c := &Client{grant: permit, exchange: func(context.Context, string, []byte, bool, func() error) (fields, []byte, error) {
			return nil, []byte("partial"), tc.cause
		}}
		if b, err := c.Get(t.Context(), "result"); err != tc.want || b != nil {
			t.Fatal("failed exchange disclosed data", err)
		}
	}
	for _, body := range []string{"", "x"} {
		h := fmt.Sprintf(`{"ok":true,"size":1,"sha256":"%s"}`, digest([]byte("x")))
		r := io.MultiReader(strings.NewReader(h+"\n"+body), iotest.ErrReader(ErrTimeout))
		if _, b, err := readReply(r, true); err != ErrTimeout || b != nil {
			t.Fatal("download timeout treated as an ordinary end", err)
		}
	}
}

func TestTransferClientListRevocation(t *testing.T) {
	s := NewServer(nil)
	if err := s.Publish("result", []byte("synth")); err != nil {
		t.Fatal(err)
	}
	calls := 0
	c := s.Client(func() error {
		calls++
		if calls > 1 {
			return errors.New("private")
		}
		return nil
	})
	if list, err := c.List(t.Context(), "out"); err != ErrUnreachable || list != nil || calls != 2 {
		t.Fatal("revoked list", err, calls)
	}
	for _, invalid := range []*Client{nil, new(Client), (*Server)(nil).Client(permit), new(Server).Client(permit), s.Client(nil)} {
		if _, err := invalid.Put(t.Context(), "empty", nil); err != ErrNotConfigured {
			t.Fatal(err)
		}
	}
}
