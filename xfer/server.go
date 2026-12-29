package xfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A committed entry owns immutable bytes. During an upload a hidden entry
// reserves directory space without making unverified bytes available.
type file struct {
	bytes    []byte
	disk     *diskFile
	hash     string
	modified time.Time
	reserved int
}

type Server struct {
	mu      sync.Mutex
	now     func() time.Time
	in, out map[string]file
	serial  uint64
	disk    *diskStore
	pipe    *pipeArea
	audit   auditLog
}

func NewServer(now func() time.Time) *Server {
	if now == nil {
		now = time.Now
	}
	return &Server{now: now, in: make(map[string]file), out: make(map[string]file)}
}

// Input is a workspace-side read of a completed upload. It is deliberately
// absent from Client, whose only permitted download source is out.
func (s *Server) Input(name string) ([]byte, error) {
	if !validName(name) {
		return nil, ErrBadName
	}
	if s.pipe != nil {
		return s.workspacePipe(pipeInput, name, nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready() {
		return nil, ErrUnavailable
	}
	f, ok := s.in[name]
	if !ok {
		return nil, ErrNotFound
	}
	if f.disk != nil {
		body, code := f.disk.read(f.hash)
		if code != "" {
			return nil, code
		}
		return body, nil
	}
	return slices.Clone(f.bytes), nil
}

// Publish installs or replaces an output on the workspace side. Readers
// already in flight retain a coherent snapshot of the previous version.
func (s *Server) Publish(name string, data []byte) error {
	if !validName(name) {
		return ErrBadName
	}
	if len(data) > MaxFileSize {
		return ErrTooBig
	}
	if s.pipe != nil {
		_, err := s.workspacePipe(pipePublish, name, data)
		return err
	}
	f := file{modified: s.now(), hash: digest(data)}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready() {
		return ErrUnavailable
	}
	if s.disk != nil {
		return s.publishDisk(name, data, f)
	}
	f.bytes = slices.Clone(data)
	s.out[name] = f
	return nil
}

type header map[string]any

func (s *Server) list(which string) header {
	s.mu.Lock()
	if !s.ready() {
		s.mu.Unlock()
		return nil
	}
	dir := s.in
	if which == "out" {
		dir = s.out
	}
	items := make([]Item, 0, len(dir))
	for name, f := range dir {
		if validName(name) && (f.disk == nil || f.disk.matches()) {
			items = append(items, Item{name, int64(f.size()), f.modified.UnixNano()})
		}
	}
	s.mu.Unlock()
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return header{"items": items[:min(ListLimit, len(items))], "truncated": len(items) > ListLimit}
}

func (s *Server) sweep(ctx context.Context, arg string) (header, Error) {
	days, err := strconv.ParseUint(arg, 10, 16)
	if err != nil || days < 1 || days > 3650 {
		return nil, ErrBadRequest
	}
	now := s.now()
	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
	tempCutoff := now.Add(-time.Hour)
	removed := 0
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return nil, ErrTimeout
	}
	if !s.ready() {
		return nil, ErrUnavailable
	}
	for name, f := range s.in {
		if strings.HasPrefix(name, tempPrefix) && f.modified.Before(tempCutoff) || validName(name) && f.modified.Before(cutoff) {
			if f.disk != nil && !f.disk.remove() {
				continue
			}
			delete(s.in, name)
			removed++
		}
	}
	return header{"removed": removed}, ""
}

func existing(name, hash string, f file) (header, Error) {
	if f.hash != hash {
		return nil, ErrExistsDifferent
	}
	if f.disk != nil {
		if _, code := f.disk.read(f.hash); code != "" {
			return nil, ErrExistsDifferent
		}
	}
	return header{"name": name, "result": "exists-same"}, ""
}

func (s *Server) reserve(name, hash string, n int) (string, header, Error) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready() {
		return "", nil, ErrUnavailable
	}
	if f, ok := s.in[name]; ok {
		reply, code := existing(name, hash, f)
		if code == ErrExistsDifferent {
			// This is a normal rejection before reading the body. Keep
			// it distinct from a collision while committing the upload.
			reply = header{"err": code}
		}
		return "", reply, code
	}
	used := 0
	for _, f := range s.in {
		used += f.size() + f.reserved
	}
	if len(s.in) >= MaxFiles || used+n > MaxDirectorySize {
		return "", nil, ErrFull
	}
	ticket := s.nextTicket()
	stage := file{modified: now, reserved: n}
	if s.disk != nil {
		stage.disk = newDiskFile(s.disk.in, ticket)
		if stage.disk == nil {
			return "", nil, ErrUnavailable
		}
	}
	s.in[ticket] = stage
	return ticket, nil, ""
}

func (s *Server) put(ctx context.Context, grant func() error, args []string, input io.Reader) (header, Error) {
	name, code := decodeName(args[0])
	if code != "" {
		return nil, code
	}
	size, err := strconv.ParseUint(args[1], 10, 64)
	if err != nil || len(args[1]) > 12 {
		return nil, ErrBadSize
	}
	if size > MaxFileSize {
		return nil, ErrTooBig
	}
	want := args[2]
	if !validDigest(want) {
		return nil, ErrBadHash
	}
	ticket, reply, code := s.reserve(name, want, int(size))
	if ticket == "" {
		return reply, code
	}
	defer func() {
		if ticket != "" {
			s.mu.Lock()
			if p := s.in[ticket].disk; p != nil {
				p.remove()
			}
			delete(s.in, ticket)
			s.mu.Unlock()
		}
	}()
	capacity := int(size)
	if s.disk != nil {
		capacity = min(capacity, ChunkSize)
	}
	data := make([]byte, capacity)
	h := sha256.New()
	for offset := 0; offset < int(size); {
		if ctx.Err() != nil {
			return nil, ErrTimeout
		}
		start := offset
		if s.disk != nil {
			start = 0
		}
		chunk := data[start : start+min(ChunkSize, int(size)-offset)]
		if _, err := io.ReadFull(input, chunk); err != nil {
			if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrTimeout) {
				return nil, ErrTimeout
			}
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, ErrUnavailable
			}
			return nil, ErrBadSize
		}
		h.Write(chunk)
		if s.disk != nil && !s.appendDisk(ticket, chunk) {
			return nil, ErrUnavailable
		}
		offset += len(chunk)
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		return nil, ErrBadHash
	}
	if ctx.Err() != nil {
		return nil, ErrTimeout
	}
	if grant() != nil {
		return nil, ErrUnreachable
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return nil, ErrTimeout
	}
	stage, ok := s.in[ticket]
	if !ok || !s.ready() {
		return nil, ErrUnavailable
	}
	if f, ok := s.in[name]; ok {
		return existing(name, want, f)
	}
	if stage.disk != nil {
		if !stage.disk.commit(int(size), want) {
			return nil, ErrUnavailable
		}
		if ctx.Err() != nil {
			return nil, ErrTimeout
		}
		data = nil
	}
	delete(s.in, ticket)
	ticket = ""
	s.in[name] = file{bytes: data, disk: stage.disk, hash: want, modified: now}
	return header{"name": name, "result": "stored"}, ""
}

func (s *Server) get(arg string) (header, []byte, Error) {
	name, code := decodeName(arg)
	if code != "" {
		return nil, nil, code
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready() {
		return nil, nil, ErrUnavailable
	}
	f, ok := s.out[name]
	if !ok {
		return nil, nil, ErrNotFound
	}
	if f.disk != nil {
		f.bytes, code = f.disk.read(f.hash)
		if code != "" {
			return nil, nil, code
		}
	}
	if len(f.bytes) > MaxFileSize {
		return nil, nil, ErrTooBig
	}
	return header{"size": len(f.bytes), "sha256": f.hash}, f.bytes, ""
}

// serve handles one command supplied separately from its raw input.
// A revoked transport returns no protocol header, matching a failed channel.
func (s *Server) serve(ctx context.Context, grant func() error, command string, input io.Reader, output io.Writer) {
	if grant == nil || ctx.Err() != nil {
		return
	}
	if grant() != nil || ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, serverLimit)
	defer cancel()
	// Either direction can stall. The earlier of the client and receiver
	// deadlines releases both pipes, including an unread download body.
	stop := context.AfterFunc(ctx, func() {
		if pipe, ok := input.(*io.PipeReader); ok {
			pipe.CloseWithError(ErrTimeout)
		}
		if pipe, ok := output.(*io.PipeWriter); ok {
			pipe.CloseWithError(ErrTimeout)
		}
	})
	defer stop()
	words := parseRequest(command)
	var reply header
	var data []byte
	var code Error
	verb, size := "?", 0
	if words == nil {
		code = ErrBadRequest
	} else {
		verb = words[0]
		switch verb {
		case "ls":
			reply = s.list(words[1])
			if reply == nil {
				code = ErrUnavailable
			}
		case "put":
			reply, code = s.put(ctx, grant, words[1:], input)
			if reply != nil {
				size, _ = strconv.Atoi(words[2])
			}
		case "get":
			reply, data, code = s.get(words[1])
			size = len(data)
		case "sweep":
			reply, code = s.sweep(ctx, words[1])
		}
	}
	if code == ErrUnreachable {
		return
	}
	if code != "" {
		reply = header{"ok": false, "err": code}
	} else {
		reply["ok"] = true
	}
	if json.NewEncoder(output).Encode(reply) != nil || writeChunks(output, data) != nil {
		// The receiver may have committed a put before the return pipe
		// failed. A retry with identical bytes will see exists-same.
		return
	}
	s.record(verb, code, size)
}
