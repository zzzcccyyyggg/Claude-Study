package vmagent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

const partialLifetime = 7 * 24 * time.Hour

type folderTransfer struct {
	path   string
	orig   os.FileInfo
	size   int64
	last   time.Time
	active bool
	file   *os.File
	// Only uploads have records. Source handles for downloads are read-only.
	record *station.PutRecord
	key    string
	done   []bool
	next   map[int]int
}

var (
	errFolderChanged  = fileFailure("changed", "文件在传输期间已变化，请重试")
	errFolderChecksum = fileFailure("checksum", "文件内容和校验值不一致")
	errFolderSize     = fileFailure("size", "文件长度无效")
	errFolderQuota    = fileFailure("quota", "算力站文件夹空间不足")
	errFolderChunk    = fileFailure("badchunk", "文件分块校验失败")
)

func validHash(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (f *FolderService) expire() {
	now := f.now()
	live := map[string]bool{}
	for token, x := range f.running {
		ttl := time.Minute
		if x.active {
			ttl = 5 * time.Minute
		}
		if now.Sub(x.last) >= ttl {
			f.release(token)
		} else {
			live[x.key] = true
		}
	}
	if now.Before(f.nextSweep) {
		return
	}
	f.nextSweep = now.Add(time.Hour)
	dir, err := f.parts.Open(".")
	if err != nil {
		return
	}
	defer dir.Close()
	// Remove only old, regular resume pairs in this private staging root.
	for {
		items, e := dir.ReadDir(128)
		for _, item := range items {
			name := item.Name()
			key, ok := strings.CutSuffix(name, ".json")
			if !ok || !validHash(key) || live[key] {
				continue
			}
			st, err := item.Info()
			if err != nil || !st.Mode().IsRegular() || now.Sub(st.ModTime()) < partialLifetime {
				continue
			}
			part := key + ".part"
			ps, err := f.parts.Lstat(part)
			if err == nil {
				if !ps.Mode().IsRegular() || now.Sub(ps.ModTime()) < partialLifetime {
					continue
				}
				if f.parts.Remove(part) != nil {
					continue
				}
			} else if !os.IsNotExist(err) {
				continue
			}
			_ = f.parts.Remove(name)
		}
		if e != nil {
			return
		}
	}
}
func (f *FolderService) release(token string) {
	if x := f.running[token]; x != nil {
		_ = x.file.Close()
		delete(f.running, token)
	}
}
func (f *FolderService) busy(rel string) bool {
	p := strings.ToLower(rel)
	for _, x := range f.running {
		q := strings.ToLower(x.path)
		if p == q || strings.HasPrefix(q, p+"/") || strings.HasPrefix(p, q+"/") {
			return true
		}
	}
	return false
}
func unchanged(old, now os.FileInfo) bool {
	if old == nil || now == nil {
		return old == nil && now == nil
	}
	return os.SameFile(old, now) && fileVersion(old) == fileVersion(now)
}
func (f *FolderService) target(rel string) (os.FileInfo, error) {
	r, leaf, err := f.parent(rel, true)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	info, e := r.Lstat(leaf)
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	if info.IsDir() {
		return nil, fileFailure("exists", "目标是一个文件夹")
	}
	if !info.Mode().IsRegular() {
		return nil, errFolderSpecial
	}
	return info, nil
}
func (f *FolderService) source(rel string) (*os.File, os.FileInfo, error) {
	r, leaf, err := f.parent(rel, false)
	if err != nil {
		return nil, nil, err
	}
	defer r.Close()
	st, err := r.Lstat(leaf)
	if err != nil {
		return nil, nil, err
	}
	if st.IsDir() {
		return nil, nil, fileFailure("isdir", "这是一个文件夹，一次只能取一个文件")
	}
	if !st.Mode().IsRegular() {
		return nil, nil, errFolderSpecial
	}
	return openCopySource(r, leaf)
}
func (f *FolderService) room(n int64, previous os.FileInfo) bool {
	if previous != nil {
		n -= previous.Size()
	}
	return n <= 0 || f.quota < 0 || n <= f.quota-f.AddedBytes()
}
func digestReader(ctx context.Context, r io.Reader) (string, error) {
	h := sha256.New()
	buf := make([]byte, 256<<10)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := r.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// install writes and verifies a private file, rechecks the destination and
// publishes only whole, valid data. Existing files survive every failed check.
func (f *FolderService) install(ctx context.Context, x *folderTransfer, src io.Reader, hash string) error {
	if !f.room(x.size, x.orig) {
		return errFolderQuota
	}
	r, leaf, err := f.parent(x.path, false)
	if err != nil {
		return err
	}
	defer r.Close()
	sum := sha256.New()
	tmp, err := stageCopy(ctx, r, io.TeeReader(src, sum), x.size)
	if err != nil {
		return err
	}
	defer r.Remove(tmp)
	if hex.EncodeToString(sum.Sum(nil)) != hash {
		return errFolderChecksum
	}
	now, e := r.Lstat(leaf)
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	if !unchanged(x.orig, now) {
		return errFolderChanged
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	delta := x.size
	if x.orig == nil {
		err = r.Link(tmp, leaf)
	} else {
		delta -= x.orig.Size()
		err = r.Rename(tmp, leaf)
	}
	if err != nil {
		return err
	}
	f.account(delta)
	f.known[hash] = x.path
	return nil
}
func (f *FolderService) put(ctx context.Context, q proto.PutReq) (proto.PutReply, error) {
	var out proto.PutReply
	rel, e := station.CleanRel(q.Path)
	if e != nil || strings.HasSuffix(q.Path, "/") {
		return out, errFolderPath
	}
	if station.Protected(rel) {
		return out, errFolderProtected
	}
	if q.Tool != "" {
		pin, found := station.LookupTool(q.Tool)
		if !found || !pin.Matches(q) {
			return out, fileFailure("badtool", "工具编号、文件名、大小或摘要不符")
		}
		return out, fileFailure("unsupported", "离线环境未接入工具安装")
	}
	if !validHash(q.Sha256) || q.Size < 0 || q.Size <= station.InlineBytes && int64(len(q.Data)) != q.Size || q.Size > station.InlineBytes && len(q.Data) != 0 {
		return out, errFolderRequest
	}
	if f.busy(rel) {
		return out, errFolderBusy
	}
	if q.Size <= station.InlineBytes && fmt.Sprintf("%x", sha256.Sum256(q.Data)) != q.Sha256 {
		return out, errFolderChecksum
	}
	info, err := f.target(rel)
	if err != nil {
		return out, err
	}
	if info != nil {
		if info.Size() == q.Size {
			in, st, err := f.source(rel)
			if err != nil {
				return out, err
			}
			got, err := digestReader(ctx, in)
			after, se := in.Stat()
			err = errors.Join(err, in.Close())
			if err != nil {
				return out, err
			}
			// Both the open handle and the current name must still denote
			// the original file after a potentially long digest operation.
			current, ce := f.target(rel)
			if se != nil || ce != nil || !unchanged(info, st) || !unchanged(st, after) || !unchanged(st, current) {
				return out, errFolderChanged
			}
			if got == q.Sha256 {
				f.known[got] = rel
				return proto.PutReply{Same: true}, nil
			}
		}
		if !q.Force {
			return out, errFolderExists
		}
	}
	if !f.room(q.Size, info) {
		return out, errFolderQuota
	}
	x := &folderTransfer{path: rel, orig: info, size: q.Size, last: f.now()}
	if q.Size <= station.InlineBytes {
		if err = f.install(ctx, x, bytes.NewReader(q.Data), q.Sha256); err != nil {
			return out, err
		}
		return proto.PutReply{Done: true}, nil
	}
	if from := f.known[q.Sha256]; from != "" && from != rel {
		in, other, e := f.source(from)
		if e == nil {
			if other.Size() == q.Size {
				e = f.install(ctx, x, in, q.Sha256)
			} else {
				e = errFolderChanged
			}
			in.Close()
			if e == nil {
				return proto.PutReply{Done: true, From: from}, nil
			}
			if e != errFolderChecksum && e != errFolderChanged {
				return out, e
			}
		}
		delete(f.known, q.Sha256)
	}
	if q.Xfer == "" || len(f.running) >= station.MaxTransfers || f.running[q.Xfer] != nil {
		return out, errFolderBusy
	}
	// Bound the resume table independently of a possibly untrusted size.
	if q.Size > 65536<<30 {
		return out, errFolderSize
	}
	if err = f.prepare(x, q.Sha256); err != nil {
		return out, err
	}
	f.running[q.Xfer] = x
	missing := 0
	for _, v := range x.done {
		if !v {
			missing++
		}
	}
	return proto.PutReply{Xfer: q.Xfer, Chunk: station.ChunkSize, Conns: station.Connections(missing), Z: []string{"zlib"}, Have: station.DoneRanges(x.done)}, nil
}

func (f *FolderService) get(ctx context.Context, q proto.GetReq) (any, error) {
	rel, e := station.CleanRel(q.Path)
	if e != nil || rel == "" || q.Free < 0 || q.Max < 0 {
		return nil, errFolderRequest
	}
	in, st, err := f.source(rel)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			in.Close()
		}
	}()
	n := st.Size()
	if q.Max > 0 && n > q.Max {
		return nil, fileFailure("toolarge", "文件超过本次下载限额")
	}
	if q.Free > 0 && n > q.Free {
		return nil, fileFailure("nospace", "隔离区那边空间不足")
	}
	out := proto.GetReply{Size: n, MTime: st.ModTime().UTC()}
	if n <= station.InlineBytes {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		b, e := io.ReadAll(io.LimitReader(in, n+1))
		if e != nil || int64(len(b)) != n {
			return nil, errFolderChanged
		}
		cur, e := in.Stat()
		if e != nil || !unchanged(st, cur) {
			return nil, errFolderChanged
		}
		out.Sha256 = fmt.Sprintf("%x", sha256.Sum256(b))
		// Preserve the empty data field: the original PC decides the mode by key presence.
		if n == 0 {
			return map[string]any{"size": 0, "mtime": out.MTime, "sha256": out.Sha256, "data": ""}, nil
		}
		out.Data = b
		return out, nil
	}
	if q.Xfer == "" || len(f.running) >= station.MaxTransfers || f.running[q.Xfer] != nil || f.busy(rel) {
		return nil, errFolderBusy
	}
	f.running[q.Xfer] = &folderTransfer{path: rel, orig: st, size: n, last: f.now(), file: in}
	keep = true
	out.Xfer = q.Xfer
	out.Chunk = station.ChunkSize
	out.Conns = station.Connections(station.FolderBlocks(n))
	out.Z = []string{"zlib"}
	return out, nil
}

func (f *FolderService) saveRecord(x *folderTransfer) error {
	x.record.Done = station.DoneRanges(x.done)
	b, err := json.Marshal(x.record)
	if err != nil {
		return err
	}
	// Replace the record only after flushing a new, exclusively created
	// file. Never reopen a predictable path for truncation.
	tmp, err := stageCopy(context.Background(), f.parts, bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return err
	}
	if err = f.parts.Rename(tmp, x.key+".json"); err != nil {
		f.parts.Remove(tmp)
		return err
	}
	return nil
}

// restoreFolderRecord only accepts a matching upload and complete integer
// pairs. Decoding directly into [2]int would pad short arrays with zero,
// discard extra endpoints and treat null as a valid block zero.
func restoreFolderRecord(raw []byte, want *station.PutRecord, done []bool) bool {
	var old struct {
		station.PutRecord
		Done json.RawMessage `json:"done"`
	}
	if json.Unmarshal(raw, &old) != nil || old.V != want.V || old.Tool != want.Tool ||
		old.Path != want.Path || old.Size != want.Size || old.Sha256 != want.Sha256 || old.Chunk != want.Chunk {
		return false
	}
	// DoneRanges encodes a new transfer as null. Older records may omit it.
	if len(old.Done) == 0 || bytes.Equal(old.Done, []byte("null")) {
		return true
	}
	dec := json.NewDecoder(bytes.NewReader(old.Done))
	delim := func(want json.Delim) bool {
		token, err := dec.Token()
		return err == nil && token == want
	}
	if !delim('[') {
		return false
	}
	var ranges [][2]int
	for dec.More() {
		if len(ranges) >= len(done) || !delim('[') {
			return false
		}
		var lo, hi *int
		if dec.Decode(&lo) != nil || lo == nil || dec.Decode(&hi) != nil || hi == nil || !delim(']') {
			return false
		}
		ranges = append(ranges, [2]int{*lo, *hi})
	}
	return delim(']') && station.ExpandRanges(ranges, done) == nil
}

func (f *FolderService) prepare(x *folderTransfer, sha string) error {
	x.key = fmt.Sprintf("%x", sha256.Sum256([]byte(x.path)))
	x.record = &station.PutRecord{V: 1, Path: x.path, Size: x.size, Sha256: sha, Chunk: station.ChunkSize}
	x.done = make([]bool, station.FolderBlocks(x.size))
	x.next = map[int]int{}
	key := x.key
	jsonPath := key + ".json"
	part := key + ".part"
	use := false
	ps, pe := f.parts.Lstat(part)
	if pe != nil && !os.IsNotExist(pe) {
		return pe
	}
	if pe == nil && (!ps.Mode().IsRegular() || !toolFileOwner(ps)) {
		return errFolderSpecial
	}
	st, e := f.parts.Lstat(jsonPath)
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	if e == nil && (!st.Mode().IsRegular() || !toolFileOwner(st)) {
		return errFolderSpecial
	}
	if e == nil && st.Size() <= 64<<20 && f.now().Sub(st.ModTime()) < partialLifetime {
		in, e := f.parts.OpenFile(jsonPath, toolReadFlags, 0)
		if e != nil {
			return e
		}
		now, se := in.Stat()
		if se != nil || !unchanged(st, now) || !toolFileHandleOK(in) || !toolFileOwner(now) {
			in.Close()
			return errFolderChanged
		}
		raw, e := io.ReadAll(io.LimitReader(in, st.Size()+1))
		e = errors.Join(e, in.Close())
		if e != nil || int64(len(raw)) != st.Size() {
			return errFolderChanged
		}
		if pe == nil && ps.Size() <= x.size && restoreFolderRecord(raw, x.record, x.done) {
			use = true
			for i, v := range x.done {
				if v && int64(i)*station.ChunkSize+int64(station.FolderChunk(x.size, i)) > ps.Size() {
					x.done[i] = false
				}
			}
		}
	}
	flags := os.O_RDWR | toolReadFlags
	if !use {
		clear(x.done)
		if pe == nil {
			if current, err := f.parts.Lstat(part); err != nil || !unchanged(ps, current) {
				return errFolderChanged
			}
			if err := f.parts.Remove(part); err != nil {
				return err
			}
		}
		flags |= os.O_CREATE | os.O_EXCL
	}
	var err error
	x.file, err = f.parts.OpenFile(part, flags, 0600)
	if err != nil {
		return err
	}
	cur, se := x.file.Stat()
	if se != nil || !cur.Mode().IsRegular() || !toolFileOwner(cur) || !toolFileHandleOK(x.file) || use && !unchanged(ps, cur) {
		x.file.Close()
		return errFolderSpecial
	}
	if err = f.saveRecord(x); err != nil {
		x.file.Close()
		return err
	}
	return nil
}

func (f *FolderService) slice(ctx context.Context, q station.FileSlice) (any, error) {
	x := f.running[q.Xfer]
	if q.Op == "release" {
		f.release(q.Xfer)
		return struct{}{}, nil
	}
	if x == nil {
		return nil, fileFailure("expired", "这次传输已经过期了")
	}
	x.last = f.now()
	x.active = true
	if x.record == nil {
		return f.download(ctx, q, x)
	}
	switch q.Op {
	case "write":
		n := station.FolderChunk(x.size, q.Index)
		if n == 0 || len(q.Data) == 0 || len(q.Data) > station.FileFrame || q.Offset < 0 || q.Offset > int64(n-len(q.Data)) {
			return nil, errFolderChunk
		}
		if q.Offset != 0 && q.Offset != int64(x.next[q.Index]) {
			return nil, errFolderChunk
		}
		start := int64(q.Index) * station.ChunkSize
		if x.done[q.Index] {
			// A PC data lane can disappear after the block is durable but
			// before the ack reaches the sender. Accept an identical replay
			// without writing a byte. Still verify the final block digest.
			staged := make([]byte, len(q.Data))
			if _, e := x.file.ReadAt(staged, start+q.Offset); e != nil || !bytes.Equal(staged, q.Data) {
				delete(x.next, q.Index)
				return nil, errFolderChunk
			}
		} else if _, err := x.file.WriteAt(q.Data, start+q.Offset); err != nil {
			return nil, err
		}
		next := int(q.Offset) + len(q.Data)
		x.next[q.Index] = next
		if next == n {
			got, e := digestReader(ctx, io.NewSectionReader(x.file, start, int64(n)))
			if e != nil || got != q.SHA256 {
				delete(x.next, q.Index)
				return nil, errFolderChunk
			}
			if x.done[q.Index] {
				delete(x.next, q.Index)
				return struct{}{}, nil
			}
			if e = x.file.Sync(); e != nil {
				return nil, e
			}
			x.done[q.Index] = true
			delete(x.next, q.Index)
			if e = f.saveRecord(x); e != nil {
				x.done[q.Index] = false
				return nil, e
			}
		}
		return struct{}{}, nil
	case "commit":
		for _, ok := range x.done {
			if !ok {
				return nil, fileFailure("notdone", "分块尚未收齐")
			}
		}
		e := f.install(ctx, x, f.checkingReader(ctx, io.NewSectionReader(x.file, 0, x.size)), x.record.Sha256)
		f.release(q.Xfer)
		if e == nil || errors.Is(e, errFolderChecksum) {
			_ = f.parts.Remove(x.key + ".part")
			_ = f.parts.Remove(x.key + ".json")
		}
		return struct{}{}, e
	}
	return nil, errFolderRequest
}
func (f *FolderService) download(ctx context.Context, q station.FileSlice, x *folderTransfer) (any, error) {
	check := func() bool {
		r, leaf, e := f.parent(x.path, false)
		if e != nil {
			return false
		}
		defer r.Close()
		st, e := r.Lstat(leaf)
		return e == nil && unchanged(x.orig, st)
	}
	if !check() {
		return nil, errFolderChanged
	}
	switch q.Op {
	case "read":
		n := station.FolderChunk(x.size, q.Index)
		if n == 0 || q.Offset < 0 || q.Offset >= int64(n) {
			return nil, errFolderChunk
		}
		b := make([]byte, min(station.FileFrame, n-int(q.Offset)))
		if _, e := x.file.ReadAt(b, int64(q.Index)*station.ChunkSize+q.Offset); e != nil || !check() {
			return nil, errFolderChanged
		}
		return station.FileSlice{Data: b}, nil
	case "sum":
		sha, err := digestReader(ctx, f.checkingReader(ctx, io.NewSectionReader(x.file, 0, x.size)))
		if err != nil || !check() {
			return nil, errFolderChanged
		}
		f.known[sha] = x.path
		f.release(q.Xfer)
		return proto.SumReply{Size: x.size, Sha256: sha}, nil
	}
	return nil, errFolderRequest
}
