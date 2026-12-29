package xfer

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// Every server owns a fresh tree. Client names are logical names only: even
// names with Windows device syntax never become local path components.
type diskStore struct {
	root, in, out *os.Root
	identity      os.FileInfo
	closed        bool
	closeErr      error
}

// A stage owns a writer until commit or cancellation. Once published,
// only its location and identity are retained. Server.mu protects both.
type diskFile struct {
	dir    *os.Root
	leaf   string
	info   os.FileInfo
	writer *os.File
}

// NewDiskServer creates a temporary isolated backing store. Close it when
// its channel is retired. Recovery uses the caller's event log, not this tree.
func NewDiskServer(now func() time.Time) (*Server, error) {
	path, err := os.MkdirTemp("", "wscompute-xfer-")
	if err != nil {
		return nil, ErrUnavailable
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		_ = os.Remove(path) // only the empty directory we just created
		return nil, ErrUnavailable
	}
	d := &diskStore{root: root}
	d.identity, err = root.Stat(".")
	if err != nil || !d.owned() {
		root.Close()
		return nil, ErrUnavailable
	}
	for _, sub := range []struct {
		name string
		to   **os.Root
	}{{"in", &d.in}, {"out", &d.out}} {
		if err = root.Mkdir(sub.name, 0700); err == nil {
			*sub.to, err = root.OpenRoot(sub.name)
		}
		if err != nil || !d.sameDir(sub.name, *sub.to) {
			d.close()
			return nil, ErrUnavailable
		}
	}
	s := NewServer(now)
	s.disk = d
	return s, nil
}

func (d *diskStore) owned() bool {
	info, err := os.Lstat(d.root.Name())
	return err == nil && info.IsDir() && os.SameFile(info, d.identity)
}

func (d *diskStore) sameDir(name string, dir *os.Root) bool {
	info, err := d.root.Lstat(name)
	if err != nil || !info.IsDir() {
		return false
	}
	actual, err := dir.Stat(".")
	return err == nil && os.SameFile(info, actual)
}

func (s *Server) ready() bool {
	d := s.disk
	return d == nil || !d.closed && d.owned() && d.sameDir("in", d.in) && d.sameDir("out", d.out)
}

// Never recursively delete through a path. Each child is flat and owned by
// this instance. Removing a symlink in a child never follows its target.
func (d *diskStore) close() error {
	if d.closed {
		return d.closeErr
	}
	d.closed = true
	check := func(err error) {
		if err != nil {
			d.closeErr = ErrUnavailable
		}
	}
	clear := func(name string, dir *os.Root) {
		if dir == nil {
			return
		}
		f, err := dir.Open(".")
		check(err)
		if err == nil {
			names, e := f.Readdirnames(-1)
			check(e)
			check(f.Close())
			for _, leaf := range names {
				check(dir.Remove(leaf))
			}
		}
		same := d.sameDir(name, dir)
		check(dir.Close())
		if same {
			check(d.root.Remove(name))
		} else {
			d.closeErr = ErrUnavailable
		}
	}
	clear("in", d.in)
	clear("out", d.out)
	own := d.owned()
	path := d.root.Name()
	check(d.root.Close())
	if own {
		check(os.Remove(path))
	} else {
		d.closeErr = ErrUnavailable
	}
	return d.closeErr
}

// Close invalidates disk-backed operations, closes pending writers and removes
// this instance's files. On an in-memory server it is a no-op.
func (s *Server) Close() error {
	if s != nil && s.pipe != nil {
		return s.closePipe()
	}
	if s == nil || s.disk == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.in {
		if f.disk != nil && f.disk.writer != nil {
			f.disk.writer.Close()
		}
	}
	clear(s.in)
	clear(s.out)
	return s.disk.close()
}

func (s *Server) nextTicket() string {
	s.serial++
	return tempPrefix + strconv.FormatUint(s.serial, 16)
}

func newDiskFile(dir *os.Root, ticket string) *diskFile {
	f, err := dir.OpenFile(ticket, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return nil
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		dir.Remove(ticket)
		return nil
	}
	return &diskFile{dir: dir, leaf: ticket, info: info, writer: f}
}

func (p *diskFile) matches() bool {
	stat, err := p.dir.Lstat(p.leaf)
	return err == nil && stat.Mode().IsRegular() && os.SameFile(stat, p.info)
}

func (p *diskFile) remove() bool {
	if p.writer != nil {
		p.writer.Close()
		p.writer = nil
	}
	return p.matches() && p.dir.Remove(p.leaf) == nil
}

// Sync the exact object opened exclusively above. Link rather than rename
// prevents a commit from overwriting any pre-existing leaf.
func (p *diskFile) commit(size int, hash string) bool {
	if p.writer == nil || p.writer.Sync() != nil {
		return false
	}
	info, err := p.writer.Stat()
	if err != nil || info.Size() != int64(size) || !os.SameFile(info, p.info) {
		return false
	}
	// Hash the staged bytes as well as the incoming stream. In particular,
	// changing the file during the final authorization cannot yield "stored".
	h := sha256.New()
	n, err := io.Copy(h, io.NewSectionReader(p.writer, 0, int64(size)+1))
	if err != nil || n != int64(size) || hex.EncodeToString(h.Sum(nil)) != hash {
		return false
	}
	if p.writer.Close() != nil {
		return false
	}
	p.writer = nil
	p.info = info
	leaf := "file-" + strings.TrimPrefix(p.leaf, tempPrefix)
	if !p.matches() || p.dir.Link(p.leaf, leaf) != nil {
		return false
	}
	fresh := &diskFile{dir: p.dir, leaf: leaf, info: info}
	if !fresh.matches() || !p.remove() {
		fresh.remove()
		return false
	}
	p.leaf = leaf
	return true
}

func (p *diskFile) read(hash string) ([]byte, Error) {
	if !p.matches() {
		return nil, ErrUnavailable
	}
	fd, err := p.dir.Open(p.leaf)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer fd.Close()
	info, err := fd.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(p.info, info) {
		return nil, ErrUnavailable
	}
	if info.Size() > MaxFileSize {
		return nil, ErrTooBig
	}
	if info.Size() != p.info.Size() {
		return nil, ErrBadHash
	}
	data := make([]byte, int(info.Size())+1)
	n, err := io.ReadFull(fd, data)
	if err != io.ErrUnexpectedEOF && err != io.EOF {
		return nil, ErrUnavailable
	}
	data = data[:n]
	if int64(n) != info.Size() || digest(data) != hash {
		return nil, ErrBadHash
	}
	return data, ""
}

func (s *Server) publishDisk(name string, data []byte, f file) error {
	p := newDiskFile(s.disk.out, s.nextTicket())
	if p == nil {
		return ErrUnavailable
	}
	if writeChunks(p.writer, data) != nil || !p.commit(len(data), f.hash) {
		p.remove()
		return ErrUnavailable
	}
	if old, ok := s.out[name]; ok && !old.disk.remove() {
		p.remove()
		return ErrUnavailable
	}
	f.disk = p
	s.out[name] = f
	return nil
}

func (s *Server) appendDisk(ticket string, chunk []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.in[ticket].disk
	return p != nil && p.writer != nil && writeChunks(p.writer, chunk) == nil
}

func (f file) size() int {
	if f.disk != nil && f.hash != "" {
		return int(f.disk.info.Size())
	}
	return len(f.bytes)
}
