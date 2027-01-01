package vmagent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strconv"
	"wscompute/mux"
	"wscompute/station"
)

// CopyStream only sees the local station's private tree. Guest paths are
// opaque OPEN targets, never paths in the station process.
func (f *FolderService) CopyStream(ctx context.Context, ms *mux.Session, put bool, q station.VMFileRequest) (result station.VMFileResult, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rel, ok := station.GuestFilePath(q.Guest, put)
	if ms == nil || !ok || !put && q.Path != "" || put && !station.ValidSharedPath(q.Path) {
		return result, os.ErrInvalid
	}
	select {
	case f.lane <- struct{}{}:
		defer func() { <-f.lane }()
	case <-ctx.Done():
		return result, ctx.Err()
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	f.expire()
	if put {
		if cleaned, e := station.CleanRel(q.Path); e != nil || cleaned != q.Path {
			return result, errFolderPath
		}
		if f.busy(q.Path) {
			return result, errFolderBusy
		}
		result, err = f.sendVMFile(ctx, ms, q)
	} else {
		result, err = f.receiveVMFile(ctx, ms, q, rel)
	}
	// A cancelled stream wakes blocked readers/writers with a pipe error.
	// Preserve a completed commit if cancellation crossed the final reply.
	if err != nil && ctx.Err() != nil {
		return station.VMFileResult{}, ctx.Err()
	}
	return result, err
}

func openVMFile(ctx context.Context, ms *mux.Session, target string) (*mux.Stream, func(), error) {
	s, e := ms.Open(ctx, target)
	if e != nil {
		var refusal *mux.RefusedError
		if errors.As(e, &refusal) {
			return nil, nil, fileFailure("copy", "虚拟机拒绝了文件传输，请核对文件和目标目录")
		}
		return nil, nil, e
	}
	stop := context.AfterFunc(ctx, func() { s.Close() })
	return s, func() {
		if stop() {
			s.Close()
		}
	}, nil
}

func (f *FolderService) sendVMFile(ctx context.Context, ms *mux.Session, q station.VMFileRequest) (result station.VMFileResult, err error) {
	dir, name, e := f.parent(q.Path, false)
	if e != nil {
		return result, e
	}
	defer dir.Close()
	src, before, e := openCopySource(dir, name)
	if e != nil {
		return result, e
	}
	defer src.Close()
	n := before.Size()
	if code, e := station.CheckFileSize(n, q.Yes); e != nil {
		return result, fileFailure(code, e.Error())
	}
	s, done, e := openVMFile(ctx, ms, "put.atomic:"+strconv.FormatInt(n, 10)+":"+q.Guest)
	if e != nil {
		return result, e
	}
	defer done()
	sum := sha256.New()
	if _, e = io.CopyN(io.MultiWriter(s, sum), guestFileReader{ctx, src}, n); e != nil {
		return result, e
	}
	// Withhold the digest and FIN until both the handle and path still
	// identify the original file. A changed source produces a RESET.
	current, _, e := f.parent(q.Path, false)
	if e != nil {
		return result, errFolderChanged
	}
	defer current.Close()
	now, ne := current.Lstat(name)
	live, le := src.Stat()
	if ne != nil || le != nil || !unchanged(before, live) || !unchanged(before, now) || !cleanStreamEnd(src) {
		return result, errFolderChanged
	}
	if e = ctx.Err(); e != nil {
		return result, e
	}
	if e = sendFileBytes(s, sum.Sum(nil)); e != nil {
		return result, e
	}
	if e = s.CloseWrite(); e != nil {
		return result, e
	}
	b, e := io.ReadAll(io.LimitReader(s, 4097))
	if e != nil {
		return result, e
	}
	var ack PutResult
	if len(b) == 0 || len(b) > 4096 || b[0] != '{' || json.Unmarshal(b, &ack) != nil || ack.Err != "" || ack.Size != n {
		return result, fileFailure("copy", "虚拟机没有确认写入完整文件")
	}
	return station.VMFileResult{Path: q.Guest, Bytes: n}, nil
}

func (f *FolderService) receiveVMFile(ctx context.Context, ms *mux.Session, q station.VMFileRequest, rel string) (result station.VMFileResult, err error) {
	s, done, e := openVMFile(ctx, ms, "get.sized:"+q.Guest)
	if e != nil {
		return result, e
	}
	defer done()
	if e = s.CloseWrite(); e != nil {
		return result, e
	}
	var header [8]byte
	if _, e = io.ReadFull(s, header[:]); e != nil {
		return result, e
	}
	n := int64(binary.BigEndian.Uint64(header[:]))
	if code, e := station.CheckFileSize(n, q.Yes); e != nil {
		return result, fileFailure(code, e.Error())
	}
	if f.quota >= 0 && n > f.quota-f.AddedBytes() {
		return result, fileFailure("space", "算力站磁盘空间不足")
	}
	name, renamed := station.VMResultName(rel)
	dst, leaf, e := f.parent("成果/"+name, false)
	if e != nil {
		return result, e
	}
	defer dst.Close()
	sum := sha256.New()
	// stageCopy checks EOF. Bound just its reader to N so the actual stream
	// still has the digest and its own mandatory FIN for the second check.
	tmp, e := stageCopy(ctx, dst, io.TeeReader(io.LimitReader(s, n), sum), n)
	if e != nil {
		return result, e
	}
	defer dst.Remove(tmp)
	var expected [sha256.Size]byte
	if _, e = io.ReadFull(s, expected[:]); e != nil {
		return result, e
	}
	if !bytes.Equal(expected[:], sum.Sum(nil)) || !cleanStreamEnd(s) {
		return result, errFolderChecksum
	}
	current, _, e := f.parent("成果/"+name, false)
	if e != nil {
		return result, e
	}
	defer current.Close()
	a, ae := current.Stat(".")
	b, be := dst.Stat(".")
	if ae != nil || be != nil || !os.SameFile(a, b) {
		return result, errFolderChanged
	}
	for i := 0; i < 10000; i++ {
		if e = ctx.Err(); e != nil {
			return result, e
		}
		candidate := station.ResultCandidate(leaf, i)
		path := "成果/" + candidate
		if f.busy(path) {
			continue
		}
		if e = dst.Link(tmp, candidate); os.IsExist(e) {
			continue
		}
		if e != nil {
			return result, e
		}
		f.account(n)
		return station.VMFileResult{Path: path, Bytes: n, Renamed: renamed || i > 0}, nil
	}
	return result, errors.New("找不到空闲的成果文件名")
}
