package vmagent

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"wscompute/vmproto"
)

// The caller supplies a private directory, never a path from a message.
func newOutLog(dir, id string, segMax int64) (*outLog, error) {
	if err := (vmproto.ExecRead{ID: id}).Validate(); err != nil {
		return nil, err
	}
	if segMax <= 0 {
		return nil, errors.New("invalid segment size")
	}
	l := &outLog{dir: dir, id: id, segMax: segMax}
	if err := l.openSeg(); err != nil {
		return nil, err
	}
	return l, nil
}
func (l *outLog) openSeg() error {
	name := filepath.Join(l.dir, fmt.Sprintf("%s.%d", l.id, l.n))
	fp, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	l.n++
	l.cur = fp
	l.segs = append(l.segs, logSeg{path: name, start: l.end})
	if len(l.segs) > 2 {
		old := l.segs[0]
		l.segs = l.segs[1:]
		if err := os.Remove(old.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (l *outLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cur == nil {
		return 0, errors.New("outlog: closed")
	}
	written := 0
	for len(p) > 0 {
		seg := &l.segs[len(l.segs)-1]
		if seg.size == l.segMax {
			err := l.cur.Close()
			l.cur = nil
			if err != nil {
				return written, err
			}
			if err = l.openSeg(); err != nil {
				return written, err
			}
			seg = &l.segs[len(l.segs)-1]
		}
		chunk := min(int64(len(p)), l.segMax-seg.size)
		n, err := l.cur.Write(p[:chunk])
		seg.size += int64(n)
		l.end += int64(n)
		written += n
		if err != nil {
			return written, err
		}
		if n == 0 {
			return written, io.ErrShortWrite
		}
		p = p[n:]
	}
	return written, nil
}

func (l *outLog) End() int64 { l.mu.Lock(); defer l.mu.Unlock(); return l.end }

// One read stops at a segment boundary. A reader behind the rotation point
// sees the first byte still available as its new absolute offset.
func (l *outLog) readOnce(offset int64, limit int) (int64, []byte, error) {
	l.mu.Lock()
	segs, end := slices.Clone(l.segs), l.end
	l.mu.Unlock()
	if len(segs) == 0 || offset >= end || limit <= 0 {
		return offset, nil, nil
	}
	offset = max(offset, segs[0].start)
	for _, seg := range segs {
		n := seg.start + seg.size - offset
		if n <= 0 {
			continue
		}
		fp, err := os.Open(seg.path)
		if err != nil {
			return offset, nil, err
		}
		defer fp.Close()
		b := make([]byte, min(n, int64(limit)))
		read, err := fp.ReadAt(b, offset-seg.start)
		if errors.Is(err, io.EOF) {
			err = nil
		}
		return offset, b[:read], err
	}
	return offset, nil, nil
}
func (l *outLog) ReadAt(offset int64, limit int) (int64, []byte, error) {
	for i := 0; ; i++ {
		start, data, err := l.readOnce(offset, limit)
		if i == 2 || !errors.Is(err, os.ErrNotExist) {
			return start, data, err
		}
	}
}
func (l *outLog) Finish() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cur != nil {
		l.cur.Close()
		l.cur = nil
	}
}
func (l *outLog) Remove() {
	l.Finish()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.segs {
		os.Remove(s.path)
	}
	l.segs = nil
}
