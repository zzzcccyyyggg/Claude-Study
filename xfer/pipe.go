package xfer

import (
	"context"
	"encoding/binary"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The outer envelope is private to a pair of anonymous pipes. A channel
// request within it still has the original percent-encoded command, one
// JSON reply line and (only on successful download) the raw file bytes.
const (
	pipeMagic    uint32 = 0x58465231
	pipeMaxReply        = MaxFileSize + (256 << 10)
	pipeSendBody        = ^uint32(0)
	pipeRecheck         = pipeSendBody - 1
)
const (
	pipeCreate byte = iota + 1
	pipeRelease
	pipeChannel
	pipeInput
	pipePublish
)

type pipeFrame struct {
	Magic   uint32
	Op      byte
	Area    uint64
	Sec     int64
	NSec    uint32
	Command uint16
	Size    uint32
}

// PipeWorker serializes the requests for one allocation. One connection
// carries multiple independent namespaces. The worker takes ownership of
// its anonymous pipes and closes them at shutdown.
type PipeWorker struct {
	link   io.ReadWriteCloser
	turn   chan struct{}
	closed chan struct{}
	serial atomic.Uint64
	once   sync.Once
	err    error
}

type pipeArea struct {
	worker *PipeWorker
	id     uint64
	closed atomic.Bool
	once   sync.Once
	err    error
}

func NewPipeWorker(link io.ReadWriteCloser) *PipeWorker {
	w := &PipeWorker{link: link, turn: make(chan struct{}, 1), closed: make(chan struct{})}
	if link == nil {
		_ = w.Close()
	}
	return w
}

func (w *PipeWorker) Connected() bool {
	if w == nil || w.link == nil {
		return false
	}
	select {
	case <-w.closed:
		return false
	default:
		return true
	}
}

func (w *PipeWorker) Close() error {
	if w == nil || w.closed == nil {
		return nil
	}
	w.once.Do(func() {
		close(w.closed)
		if w.link != nil && w.link.Close() != nil {
			w.err = ErrUnreachable
		}
	})
	return w.err
}

// Open creates a new disk-backed namespace in the worker. A closed
// namespace is never reused, even when another one has the same names.
func (w *PipeWorker) Open(now func() time.Time) (*Server, error) {
	if !w.Connected() {
		return nil, ErrUnreachable
	}
	if now == nil {
		now = time.Now
	}
	s := &Server{now: now, pipe: &pipeArea{worker: w, id: w.serial.Add(1)}}
	_, err := s.workspacePipe(pipeCreate, "", nil)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Server) closePipe() error {
	area := s.pipe
	area.once.Do(func() {
		area.closed.Store(true)
		_, area.err = s.workspacePipe(pipeRelease, "", nil)
	})
	return area.err
}

func (s *Server) workspacePipe(op byte, name string, body []byte) ([]byte, error) {
	command := ""
	switch op {
	case pipeInput:
		command = "get " + EncodeName(name)
	case pipePublish:
		command = "put " + EncodeName(name) + " " + strconv.Itoa(len(body)) + " " + digest(body)
	}
	ctx, cancel := context.WithTimeout(context.Background(), clientLimit)
	defer cancel()
	_, data, err := s.pipeCall(ctx, op, command, body, op == pipeInput, nil)
	return data, err
}

func (s *Server) pipeCall(ctx context.Context, op byte, command string, body []byte, download bool, grant func() error) (fields, []byte, error) {
	area := s.pipe
	w := area.worker
	select {
	case <-ctx.Done():
		return nil, nil, ErrUnreachable
	case <-w.closed:
		return nil, nil, ErrUnreachable
	case w.turn <- struct{}{}:
	}
	defer func() { <-w.turn }()
	if area.closed.Load() && op != pipeRelease {
		return nil, nil, ErrUnavailable
	}
	if !w.Connected() || ctx.Err() != nil || (op == pipeChannel && (grant == nil || grant() != nil || ctx.Err() != nil)) {
		return nil, nil, ErrUnreachable
	}
	if len(command) > maxCommand || len(body) > MaxFileSize {
		return nil, nil, ErrBadRequest
	}
	// First allow an in-flight cancellation to deny the commit and read
	// its reply. A blocked peer must not hold the pipe indefinitely.
	finished := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-finished:
		case <-time.After(250 * time.Millisecond):
			_ = w.Close()
		}
	})
	defer close(finished)
	defer stop()
	now := s.now()
	req := pipeFrame{Magic: pipeMagic, Op: op, Area: area.id, Sec: now.Unix(), NSec: uint32(now.Nanosecond()),
		Command: uint16(len(command)), Size: uint32(len(body))}
	broken := func() (fields, []byte, error) {
		_ = w.Close()
		return nil, nil, ErrUnreachable
	}
	if binary.Write(w.link, binary.BigEndian, req) != nil || writeChunks(w.link, []byte(command)) != nil {
		return broken()
	}

	put := op == pipeChannel && strings.HasPrefix(command, "put ")
	sent, checked, allowed := false, false, false
	for {
		var size uint32
		if binary.Read(w.link, binary.BigEndian, &size) != nil {
			return broken()
		}
		switch size {
		case pipeSendBody:
			if sent || checked || len(body) == 0 || (!put && op != pipePublish) {
				return broken()
			}
			sent = true
			if writeChunks(w.link, body) != nil {
				return broken()
			}
		case pipeRecheck:
			if !put || checked || len(body) > 0 && !sent {
				return broken()
			}
			checked = true
			decision := byte(0)
			if ctx.Err() == nil && grant() == nil && ctx.Err() == nil {
				allowed = true
				decision = 1
			}
			if writeChunks(w.link, []byte{decision}) != nil {
				return broken()
			}
		default:
			if size == 0 && checked && !allowed {
				return nil, nil, ErrUnreachable
			}
			if size == 0 || size > pipeMaxReply || checked && !allowed {
				return broken()
			}
			reply := &io.LimitedReader{R: w.link, N: int64(size)}
			head, data, err := readReply(reply, download)
			if reply.N != 0 || err == ErrUnreachable || err == ErrBadReply {
				return broken()
			}
			if put && err == nil && !allowed {
				if result, _ := field[string](head, "result"); result != "exists-same" {
					return broken()
				}
			}
			if err == nil && op == pipePublish && len(body) > 0 && !sent {
				return broken()
			}
			if op == pipeChannel {
				// Mirror the receiver's metadata-only audit for local callers.
				// Serialized puts cannot race an independent commit in this area.
				if words := parseRequest(command); words != nil {
					code, _ := err.(Error)
					n := len(data)
					if put && (err == nil || err == ErrExistsDifferent) {
						n = len(body)
					}
					s.record(words[0], code, n)
				}
			}
			return head, data, err
		}
	}
}
