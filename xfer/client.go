package xfer

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"
)

type Client struct {
	server *Server
	grant  func() error
}

// Client binds a communication-side handle to this workspace only. The
// authorizer should check current ownership and file-channel permissions.
// A nil authorizer disables the handle. It may be called multiple times.
func (s *Server) Client(authorize func() error) *Client {
	return &Client{server: s, grant: authorize}
}

type fields map[string]json.RawMessage

func field[T any](r fields, key string) (T, bool) {
	var p *T
	if raw, ok := r[key]; ok && json.Unmarshal(raw, &p) == nil && p != nil {
		return *p, true
	}
	var zero T
	return zero, false
}

// The size ceiling also admits a fully escaped listing of 200 names.
func readReply(in io.Reader, download bool) (fields, []byte, error) {
	r := bufio.NewReaderSize(in, 256<<10)
	raw, err := r.ReadSlice('\n')
	if err == bufio.ErrBufferFull {
		return nil, nil, ErrBadReply
	}
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, nil, ErrUnreachable
	}
	var obj fields
	if json.Unmarshal(raw, &obj) != nil {
		return nil, nil, ErrBadReply
	}
	ok, present := field[bool](obj, "ok")
	if !present {
		return nil, nil, ErrBadReply
	}
	if !ok {
		code, _ := field[Error](obj, "err")
		return nil, nil, serverError(code)
	}
	if !download {
		return obj, nil, nil
	}
	n, hasSize := field[int](obj, "size")
	want, hasHash := field[string](obj, "sha256")
	if !hasSize || n < 0 || n > MaxFileSize || !hasHash || len(want) != 64 {
		return nil, nil, ErrBadReply
	}
	data := make([]byte, n)
	if _, err = io.ReadFull(r, data); err != nil {
		return nil, nil, ErrBadReply
	}
	if _, err = r.ReadByte(); err != io.EOF || digest(data) != want {
		return nil, nil, ErrBadReply
	}
	return obj, data, nil
}

func (c *Client) call(ctx context.Context, command string, body []byte, download bool) (fields, []byte, error) {
	if c == nil || c.server == nil || c.server.now == nil || c.grant == nil {
		return nil, nil, ErrNotConfigured
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()

	// The receiver may reject a duplicate without reading any input.
	// Independent half-pipes let that reply pass while the sender is blocked.
	in, send := io.Pipe()
	receive, out := io.Pipe()
	stop := context.AfterFunc(ctx, func() { in.Close(); out.Close() })
	defer stop()
	var group sync.WaitGroup
	group.Go(func() {
		defer send.Close()
		_ = writeChunks(send, body)
	})
	group.Go(func() {
		defer in.Close()
		defer out.Close()
		c.server.serve(ctx, c.grant, command, in, out)
	})
	obj, data, err := readReply(receive, download)
	receive.Close()
	group.Wait()
	if ctx.Err() == context.DeadlineExceeded {
		return nil, nil, ErrTimeout
	}
	if ctx.Err() != nil {
		return nil, nil, ErrUnreachable
	}
	if err == nil && download && c.grant() != nil {
		return nil, nil, ErrUnreachable
	}
	return obj, data, err
}

// List returns the first ListLimit valid entries in name order.
func (c *Client) List(ctx context.Context, which string) ([]Item, error) {
	if which != "in" && which != "out" {
		return nil, ErrBadRequest
	}
	obj, _, err := c.call(ctx, "ls "+which, nil, false)
	if err != nil {
		return nil, err
	}
	entries, ok := field[[]json.RawMessage](obj, "items")
	if !ok {
		return nil, ErrBadReply
	}
	result := make([]Item, 0, len(entries))
	for _, entry := range entries {
		var row fields
		if json.Unmarshal(entry, &row) != nil {
			continue
		}
		name, a := field[string](row, "name")
		size, b := field[int64](row, "size")
		mtime, d := field[int64](row, "mtime_ns")
		if a && b && d {
			result = append(result, Item{name, size, mtime})
		}
	}
	return result, nil
}

// Put never overwrites an existing input. Retrying the same content
// returns "exists-same" without changing the stored modification time.
func (c *Client) Put(ctx context.Context, name string, data []byte) (string, error) {
	if len(data) > MaxFileSize {
		return "", ErrTooBig
	}
	if len(name) > maxCommand {
		return "", ErrBadRequest
	}
	cmd := "put " + EncodeName(name) + " " + strconv.Itoa(len(data)) + " " + digest(data)
	obj, _, err := c.call(ctx, cmd, data, false)
	if err != nil {
		return "", err
	}
	result, _ := field[string](obj, "result")
	if result != "stored" && result != "exists-same" {
		return "", ErrBadReply
	}
	return result, nil
}

// Get returns only a complete and verified workspace output.
func (c *Client) Get(ctx context.Context, name string) ([]byte, error) {
	if len(name) > maxCommand {
		return nil, ErrBadRequest
	}
	_, data, err := c.call(ctx, "get "+EncodeName(name), nil, true)
	return data, err
}

func (c *Client) Sweep(ctx context.Context, days int) (int, error) {
	obj, _, err := c.call(ctx, "sweep "+strconv.Itoa(days), nil, false)
	if err != nil {
		return 0, err
	}
	removed, ok := field[int](obj, "removed")
	if !ok {
		return 0, ErrBadReply
	}
	return removed, nil
}
