package vmagent

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

// FolderService is the station end of the ordinary PC file protocol. Only
// objects below the dedicated offline station tree can be addressed.
type FolderService struct {
	*FileArea
	// ArchivePath may be set before serving to remove a private staging
	// prefix. It affects ZIP names only. Reads still use the original paths.
	ArchivePath func(string) string
	// AllowReuse may further restrict which ordinary uploads can share
	// a local source on a desktop used by multiple independent batches.
	// Set it once, before serving. A nil callback keeps desktop scope.
	AllowReuse func(from, to string) bool
	tools      *desktopTools
	parts      *os.Root
	running    map[string]*folderTransfer
	life       sync.Mutex
	closed     bool
	now        func() time.Time
	nextSweep  time.Time
}

func OpenFolderService(area *FileArea) (*FolderService, error) {
	parts, _, err := copyParent(area.store.root, ".pc/offline-parts/x", true)
	if err != nil {
		return nil, err
	}
	return &FolderService{FileArea: area, parts: parts, running: make(map[string]*folderTransfer), now: time.Now}, nil
}
func (f *FolderService) Close() error {
	// Join an active ordinary file operation without waiting for an
	// unrelated fixed task or guest copy on the shared FileArea.
	f.life.Lock()
	defer f.life.Unlock()
	if f.closed {
		return nil
	}
	f.closed = true
	for token := range f.running {
		f.release(token)
	}
	return f.parts.Close()
}
func fileFailure(code, msg string) error { return &vmproto.Error{Code: code, Msg: msg} }

var (
	errFolderPath      = fileFailure("badpath", "算力站路径无效")
	errFolderExists    = fileFailure("exists", "目标已经存在（要覆盖加 -f）")
	errFolderProtected = fileFailure("protected", "不能更改算力站根目录或内置文件夹")
	errFolderSpecial   = fileFailure("badpath", "链接或特殊文件，不处理")
	errFolderBusy      = fileFailure("busy", "这个文件正在传")
	errFolderRequest   = fileFailure("badrequest", "请求看不懂")
)

func folderReply(id uint64, result any, err error) (proto.Msg, error) {
	if err == nil {
		return proto.NewMsg("reply", id, result)
	}
	b := proto.ErrorBody{Code: "io", Msg: "文件操作失败"}
	var e *vmproto.Error
	switch {
	case errors.As(err, &e):
		b.Code, b.Msg = e.Code, e.Msg
	case errors.Is(err, fs.ErrNotExist):
		b.Code, b.Msg = "notfound", "文件或文件夹不存在"
	case errors.Is(err, fs.ErrExist):
		b.Code, b.Msg = "exists", "目标已经存在"
	case errors.Is(err, context.Canceled):
		b.Code, b.Msg = "cancelled", "操作已取消"
	}
	return proto.NewMsg("error", id, b)
}

// Share a lane with vm.files to avoid racing a guest copy or quota update.
func (f *FolderService) Handle(ctx context.Context, m proto.Msg) (proto.Msg, error) {
	// ID zero is reserved for the internal fixture.folder lane. Ordinary PC
	// requests need a positive request ID so their replies cannot collide with
	// policy or station.status frames on the shared session.
	if m.ID == 0 && m.T != "fixture.folder" {
		return folderReply(m.ID, nil, errFolderRequest)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case f.lane <- struct{}{}:
		defer func() { <-f.lane }()
	case <-ctx.Done():
		return folderReply(m.ID, nil, ctx.Err())
	}
	f.life.Lock()
	defer f.life.Unlock()
	if f.closed {
		return folderReply(m.ID, nil, os.ErrClosed)
	}
	f.expire()
	if ctx.Err() != nil {
		return folderReply(m.ID, nil, ctx.Err())
	}
	var answer any
	var err error
	switch m.T {
	case "ls", "du", "rm":
		var q station.PathReq
		if station.DecodeStrict(m.Body, &q) != nil {
			return folderReply(m.ID, nil, errFolderRequest)
		}
		rel, e := station.CleanRel(q.Path)
		if e != nil {
			return folderReply(m.ID, nil, errFolderPath)
		}
		switch m.T {
		case "ls":
			answer, err = f.list(rel)
		case "du":
			answer, err = f.usage(ctx, rel)
		case "rm":
			answer, err = f.remove(ctx, rel, q.Recursive)
		}
	case "mv":
		var q station.MoveReq
		if station.DecodeStrict(m.Body, &q) != nil {
			return folderReply(m.ID, nil, errFolderRequest)
		}
		answer, err = f.move(q)
	case "put":
		var q proto.PutReq
		if station.DecodeStrict(m.Body, &q) != nil {
			return folderReply(m.ID, nil, errFolderRequest)
		}
		answer, err = f.put(ctx, q)
	case "get":
		var q proto.GetReq
		if station.DecodeStrict(m.Body, &q) != nil {
			return folderReply(m.ID, nil, errFolderRequest)
		}
		answer, err = f.get(ctx, q)
	case "fixture.folder":
		var q station.FileSlice
		if station.DecodeStrict(m.Body, &q) != nil {
			return folderReply(m.ID, nil, errFolderRequest)
		}
		answer, err = f.slice(ctx, q)
	default:
		err = errFolderRequest
	}
	return folderReply(m.ID, answer, err)
}

func (f *FolderService) parent(rel string, create bool) (*os.Root, string, error) {
	if rel == "" {
		r, e := f.desktop.OpenRoot(".")
		return r, ".", e
	}
	return copyParent(f.desktop, rel, create)
}
func toEntry(info fs.FileInfo) station.Entry {
	v := station.Entry{Name: info.Name(), Dir: info.IsDir(), MTime: info.ModTime().UTC(), Other: !info.IsDir() && !info.Mode().IsRegular()}
	if info.Mode().IsRegular() {
		v.Size = info.Size()
	}
	return v
}
func (f *FolderService) list(rel string) (station.LsReply, error) {
	r := station.LsReply{Path: rel, Entries: []station.Entry{}}
	parent, leaf, e := f.parent(rel, false)
	if e != nil {
		return r, e
	}
	defer parent.Close()
	st, e := parent.Lstat(leaf)
	if e != nil {
		return r, e
	}
	r.Dir = st.IsDir()
	if !r.Dir {
		r.Entries = append(r.Entries, toEntry(st))
		return r, nil
	}
	dir, e := parent.Open(leaf)
	if e != nil {
		return r, e
	}
	defer dir.Close()
	for {
		entries, err := dir.ReadDir(256)
		for _, ent := range entries {
			if station.InternalLeaf(ent.Name()) {
				continue
			}
			if len(r.Entries) == station.ListLimit {
				r.Truncated = true
				break
			}
			st, e := ent.Info()
			if e != nil {
				continue
			}
			r.Entries = append(r.Entries, toEntry(st))
		}
		if r.Truncated || errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return r, err
		}
	}
	slices.SortFunc(r.Entries, func(a, b station.Entry) int { return strings.Compare(a.Name, b.Name) })
	return r, nil
}

// scan never follows a link. Removal preflights every descendant before any
// mutation; usage skips special files and stops at the station's time limit.
func (f *FolderService) scan(ctx context.Context, r *os.Root, leaf string, result *station.DuReply, forRemoval bool) error {
	dir, err := r.OpenRoot(leaf)
	if err != nil {
		return err
	}
	defer dir.Close()
	limit := station.UsageLimit
	if forRemoval {
		limit = station.RemovalLimit
	}
	deadline := f.now().Add(10 * time.Second)
	seen := 0
	err = fs.WalkDir(dir.FS(), ".", func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		seen++
		if seen > limit || !forRemoval && !f.now().Before(deadline) {
			if forRemoval {
				return fileFailure("toomany", "文件太多，无法一次删除")
			}
			result.Truncated = true
			return fs.SkipAll
		}
		if station.InternalLeaf(d.Name()) {
			if forRemoval {
				return errFolderBusy
			}
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		switch {
		case info.IsDir():
			result.Dirs++
		case info.Mode().IsRegular():
			result.Files++
			result.Bytes += info.Size()
		case forRemoval:
			return errFolderSpecial
		}
		return nil
	})
	return err
}
func (f *FolderService) usage(ctx context.Context, rel string) (station.DuReply, error) {
	out := station.DuReply{Path: rel}
	r, leaf, e := f.parent(rel, false)
	if e != nil {
		return out, e
	}
	defer r.Close()
	st, e := r.Lstat(leaf)
	if e != nil {
		return out, e
	}
	if st.Mode().IsRegular() {
		out.Files = 1
		out.Bytes = st.Size()
		return out, nil
	}
	if !st.IsDir() {
		return out, errFolderSpecial
	}
	err := f.scan(ctx, r, leaf, &out, false)
	return out, err
}
func (f *FolderService) account(change int64) {
	f.mu.Lock()
	f.added = max(0, f.added+change)
	f.mu.Unlock()
}
func (f *FolderService) remove(ctx context.Context, rel string, recursive bool) (station.RmReply, error) {
	var out station.RmReply
	if station.Protected(rel) {
		return out, errFolderProtected
	}
	if f.busy(rel) {
		return out, errFolderBusy
	}
	r, leaf, e := f.parent(rel, false)
	if e != nil {
		return out, e
	}
	defer r.Close()
	st, e := r.Lstat(leaf)
	if e != nil {
		return out, e
	}
	var count station.DuReply
	switch {
	case st.IsDir():
		if !recursive {
			return out, fileFailure("isdir", "删文件夹要加 -r")
		}
		if err := f.scan(ctx, r, leaf, &count, true); err != nil {
			return out, err
		}
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if e = r.RemoveAll(leaf); e != nil {
			return out, e
		}
	case st.Mode().IsRegular():
		if e = r.Remove(leaf); e != nil {
			return out, e
		}
		count.Bytes = st.Size()
	default:
		return out, errFolderSpecial
	}
	f.account(-count.Bytes)
	f.relocateHashes(rel, "")
	out.Removed = count.Dirs + count.Files + 1
	return out, nil
}
func (f *FolderService) move(q station.MoveReq) (any, error) {
	a, ea := station.CleanRel(q.From)
	b, eb := station.CleanRel(q.To)
	if ea != nil || eb != nil {
		return nil, errFolderPath
	}
	if station.Protected(a) || station.Protected(b) {
		return nil, errFolderProtected
	}
	if f.busy(a) || f.busy(b) {
		return nil, errFolderBusy
	}
	if strings.HasPrefix(strings.ToLower(b), strings.ToLower(a)+"/") {
		return nil, fileFailure("badpath", "不能把文件夹挪到它自己里面")
	}
	from, leaf, e := f.parent(a, false)
	if e != nil {
		return nil, e
	}
	defer from.Close()
	info, e := from.Lstat(leaf)
	if e != nil {
		return nil, e
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return nil, errFolderSpecial
	}
	to, target, e := f.parent(b, false)
	if e != nil {
		return nil, e
	}
	defer to.Close()
	if _, e = to.Lstat(target); e == nil {
		return nil, errFolderExists
	} else if !os.IsNotExist(e) {
		return nil, e
	}
	// Paths were checked component by component in the private, serialized tree.
	src, e := filepath.Localize(a)
	if e != nil {
		return nil, e
	}
	dst, e := filepath.Localize(b)
	if e != nil {
		return nil, e
	}
	if err := f.desktop.Rename(src, dst); err != nil {
		return nil, err
	}
	f.relocateHashes(a, b)
	return map[string]bool{"moved": true}, nil
}
