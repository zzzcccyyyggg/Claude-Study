package vmagent

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"wscompute/station"
)

// Only a caller-provided, already routed file stream can cross this boundary.
// Its owner handles cancellation of a blocking I/O operation and final Close.
type guestFileStream interface {
	io.ReadWriter
	Confirm() error
	Refuse(string) error
	CloseWrite() error
}

// ServeGuestFile consumes one mux OPEN target. Refusals are complete replies,
// while errors returned after Confirm require the caller to reset the stream.
func (f *FileArea) ServeGuestFile(ctx context.Context, operation string, stream io.ReadWriter) error {
	s, ok := stream.(guestFileStream)
	if !ok {
		return errors.New("file stream requires open response and half-close")
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if len(operation) > 1024 {
		return s.Refuse("unknown target")
	}
	kind, rest, found := strings.Cut(operation, ":")
	if !found {
		return s.Refuse("unknown target")
	}
	switch kind {
	case "put.atomic":
		size, p, ok := strings.Cut(rest, ":")
		n, e := strconv.ParseInt(size, 10, 64)
		if !ok || e != nil || n < 0 || n > station.MaxVMFileBytes || strconv.FormatInt(n, 10) != size {
			return s.Refuse("bad size")
		}
		rel, ok := station.GuestFilePath(p, true)
		if !ok {
			return s.Refuse("bad destination")
		}
		return f.atomicPut(ctx, s, rel, n)
	case "get.sized":
		rel, ok := station.GuestFilePath(rest, false)
		if !ok {
			return s.Refuse("bad source")
		}
		return f.sizedGet(ctx, s, rel)
	default:
		return s.Refuse("unknown target")
	}
}

func cleanStreamEnd(r io.Reader) bool {
	var b [1]byte
	_, e := io.ReadFull(r, b[:])
	return e == io.EOF
}

type guestFileReader struct {
	ctx context.Context
	r   io.Reader
}

func (r guestFileReader) Read(p []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.r.Read(p)
}

func sendFileBytes(w io.Writer, b []byte) error {
	n, e := w.Write(b)
	if e == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return e
}

func (f *FileArea) atomicPut(ctx context.Context, s guestFileStream, rel string, size int64) error {
	// Stage in private state, never in an incoming project manifest or a
	// destination directory whose entries might be observed during upload.
	root := f.store.root
	work := filepath.Join(stateDir, "work-"+rand.Text())
	if e := root.Mkdir(work, 0700); e != nil {
		return s.Refuse("cannot stage file")
	}
	defer root.Remove(work)
	parent, name, e := copyParent(root, rel, true)
	if e != nil {
		return s.Refuse("cannot open destination directory")
	}
	defer parent.Close()
	before, e := parent.Lstat(name)
	perm := os.FileMode(0644)
	if e == nil {
		if !before.Mode().IsRegular() {
			return s.Refuse("invalid destination file")
		}
		check, st, err := openCopySource(parent, name)
		if err != nil {
			return s.Refuse("invalid destination file")
		}
		check.Close()
		if !unchanged(st, before) {
			return s.Refuse("cannot inspect destination")
		}
		perm = before.Mode().Perm()
	} else if !os.IsNotExist(e) {
		return s.Refuse("cannot inspect destination")
	}
	tmp := filepath.Join(work, "payload")
	out, e := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return s.Refuse("cannot stage file")
	}
	defer root.Remove(tmp)
	defer func() {
		if out != nil {
			out.Close()
		}
	}()
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = s.Confirm(); e != nil {
		return e
	}
	reader := guestFileReader{ctx, s}
	sum := sha256.New()
	var expected [sha256.Size]byte
	_, e = io.CopyN(io.MultiWriter(out, sum), reader, size)
	if e == nil {
		_, e = io.ReadFull(reader, expected[:])
	}
	if e != nil || !bytes.Equal(expected[:], sum.Sum(nil)) || !cleanStreamEnd(reader) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("incomplete file or invalid checksum")
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	e = out.Chmod(perm)
	if e == nil {
		e = out.Sync()
	}
	if ce := out.Close(); e == nil {
		e = ce
	}
	out = nil
	if e == nil {
		e = f.commitGuestFile(ctx, rel, parent, name, before, tmp)
	}
	if ctx.Err() != nil && e != nil {
		return ctx.Err()
	}
	ack := PutResult{Size: size}
	if e != nil {
		ack = PutResult{Err: "cannot commit file"}
	}
	if e = json.NewEncoder(s).Encode(ack); e != nil {
		return e
	}
	return s.CloseWrite()
}

func (f *FileArea) commitGuestFile(ctx context.Context, rel string, parent *os.Root, name string, before os.FileInfo, tmp string) error {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	root := f.store.root
	now, _, e := copyParent(root, rel, false)
	if e != nil {
		return e
	}
	defer now.Close()
	a, ea := now.Stat(".")
	b, eb := parent.Stat(".")
	if ea != nil || eb != nil || !os.SameFile(a, b) {
		return errors.New("destination directory changed")
	}
	after, e := now.Lstat(name)
	if e != nil && !os.IsNotExist(e) || !unchanged(before, after) {
		return errors.New("destination changed")
	}
	dst, e := filepath.Localize(rel)
	if e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if before == nil {
		// Like RENAME_NOREPLACE, a concurrent creator must never be overwritten.
		e = root.Link(tmp, dst)
	} else {
		e = root.Rename(tmp, dst)
	}
	if e != nil || runtime.GOOS != "linux" {
		return e
	}
	dir, e := now.Open(".")
	if e != nil {
		return e
	}
	defer dir.Close()
	return dir.Sync()
}

func (f *FileArea) sizedGet(ctx context.Context, s guestFileStream, rel string) error {
	root := f.store.root
	parent, name, e := copyParent(root, rel, false)
	if e != nil {
		return s.Refuse("cannot open source directory")
	}
	defer parent.Close()
	before, e := parent.Lstat(name)
	if e != nil || !before.Mode().IsRegular() || before.Size() < 0 || before.Size() > station.MaxVMFileBytes {
		return s.Refuse("invalid source file or size")
	}
	src, st, e := openCopySource(parent, name)
	if e != nil {
		return s.Refuse("invalid source file")
	}
	defer src.Close()
	if !unchanged(st, before) {
		return s.Refuse("invalid source file")
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = s.Confirm(); e != nil {
		return e
	}
	var header [8]byte
	binary.BigEndian.PutUint64(header[:], uint64(before.Size()))
	if e = sendFileBytes(s, header[:]); e != nil {
		return e
	}
	sum := sha256.New()
	if _, e = io.CopyN(io.MultiWriter(s, sum), guestFileReader{ctx, src}, before.Size()); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	// Both the path and the open file must still name the same version. Never
	// send a validating trailer after an interrupted or stale read.
	now, _, e := copyParent(root, rel, false)
	if e != nil {
		return errors.New("source changed during transfer")
	}
	defer now.Close()
	current, ce := now.Lstat(name)
	live, le := src.Stat()
	if ce != nil || le != nil || !unchanged(before, current) || !unchanged(before, live) || !cleanStreamEnd(src) {
		return errors.New("source changed during transfer")
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = sendFileBytes(s, sum.Sum(nil)); e != nil {
		return e
	}
	if e = s.CloseWrite(); e != nil {
		return e
	}
	if !cleanStreamEnd(guestFileReader{ctx, s}) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("unexpected download payload")
	}
	return nil
}
