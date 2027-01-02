package vmagent

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"wscompute/station"
	"wscompute/vmproto"
)

// FileArea keeps both ends in the dedicated offline fixture. The desktop tree
// lives in private state that cannot be reached by a guest file request.
const DesktopDir = ".pc/offline-station"

type FileArea struct {
	store   *DiskProjects
	desktop *os.Root
	// Serialize commits with quota checks. Waiting for the copy lane is cancellable.
	lane chan struct{}
	// The folder service serializes these optional copy hints on lane.
	known map[string]folderHash
	mu    sync.Mutex
	added int64
	quota int64
}

// OpenFileArea receives the budget left after any configured background
// usage. Published files in this desktop are charged against that budget.
func OpenFileArea(d *DiskProjects, remainingBytes int64) (*FileArea, error) {
	parent, _, err := copyParent(d.root, DesktopDir+"/x", true)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"素材", "成果", "项目", "工具箱"} {
		if e := parent.Mkdir(name, 0700); e != nil && !os.IsExist(e) {
			parent.Close()
			return nil, e
		}
		if st, e := parent.Lstat(name); e != nil || !st.IsDir() {
			parent.Close()
			return nil, errors.New("无效的离线文件目录")
		}
	}
	used, err := publishedBytes(parent.FS())
	if err != nil {
		parent.Close()
		return nil, err
	}
	return &FileArea{store: d, desktop: parent, lane: make(chan struct{}, 1), added: used, quota: remainingBytes}, nil
}
func (f *FileArea) Close() error      { return f.desktop.Close() }
func (f *FileArea) AddedBytes() int64 { f.mu.Lock(); defer f.mu.Unlock(); return f.added }

// Like du, charge each published regular name, including hard links. The
// initial count must be complete even when a user-facing du would truncate.
// WalkDir does not descend into symlinks. tree is the anchored desktop only.
func publishedBytes(tree fs.FS) (int64, error) {
	var total int64
	err := fs.WalkDir(tree, ".", func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if station.InternalLeaf(d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		n := info.Size()
		if n < 0 || n > math.MaxInt64-total {
			return errors.New("算力站文件夹用量超出范围")
		}
		total += n
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

// Anchor each component separately. Only plain directories in the private
// area are accepted, including for the read-only backup exception.
func copyParent(root *os.Root, rel string, create bool) (*os.Root, string, error) {
	parts := strings.Split(rel, "/")
	dir, err := root.OpenRoot(".")
	if err != nil {
		return nil, "", err
	}
	for _, name := range parts[:len(parts)-1] {
		leaf, e := filepath.Localize(name)
		if e != nil || name == "." || name == ".." || name == "" {
			dir.Close()
			return nil, "", os.ErrInvalid
		}
		st, e := dir.Lstat(leaf)
		if os.IsNotExist(e) && create {
			if e = dir.Mkdir(leaf, 0700); e != nil && !os.IsExist(e) {
				dir.Close()
				return nil, "", e
			}
			st, e = dir.Lstat(leaf)
		}
		if e != nil || !st.IsDir() {
			dir.Close()
			if e != nil {
				return nil, "", e
			}
			return nil, "", errors.New("复制目录不存在或不是普通目录")
		}
		next, e := dir.OpenRoot(leaf)
		dir.Close()
		if e != nil {
			return nil, "", e
		}
		dir = next
	}
	name := parts[len(parts)-1]
	leaf, e := filepath.Localize(name)
	if e != nil || name == "." || name == ".." || name == "" {
		dir.Close()
		return nil, "", os.ErrInvalid
	}
	return dir, leaf, nil
}

func openCopySource(parent *os.Root, name string) (*os.File, os.FileInfo, error) {
	st, e := parent.Lstat(name)
	if e != nil || !st.Mode().IsRegular() {
		return nil, nil, errors.New("源文件不存在或不是普通文件")
	}
	in, e := parent.Open(name)
	if e != nil {
		return nil, nil, e
	}
	current, e := in.Stat()
	if e != nil || !current.Mode().IsRegular() || !os.SameFile(st, current) || fileVersion(st) != fileVersion(current) {
		in.Close()
		return nil, nil, errors.New("源文件已变化")
	}
	return in, st, nil
}

func stageCopy(ctx context.Context, dst *os.Root, src io.Reader, n int64) (string, error) {
	tmp := ".result-" + rand.Text() + ".tmp"
	out, err := dst.OpenFile(tmp, os.O_WRONLY|os.O_EXCL|os.O_CREATE, 0600)
	if err != nil {
		return "", err
	}
	kept := false
	defer func() {
		if !kept {
			out.Close()
			dst.Remove(tmp)
		}
	}()
	buf := make([]byte, 128<<10)
	for left := n; left > 0; {
		if err = ctx.Err(); err != nil {
			return "", err
		}
		frame := buf[:min(left, int64(len(buf)))]
		if _, err = io.ReadFull(src, frame); err != nil {
			return "", err
		}
		if _, err = out.Write(frame); err != nil {
			return "", err
		}
		left -= int64(len(frame))
	}
	if _, err = io.ReadFull(src, buf[:1]); err != io.EOF {
		return "", errors.New("文件长度已变化")
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if err = out.Sync(); err != nil {
		return "", err
	}
	if err = out.Close(); err != nil {
		return "", err
	}
	kept = true
	return tmp, nil
}

func (f *FileArea) Copy(ctx context.Context, put bool, q station.VMFileRequest) (station.VMFileResult, error) {
	var result station.VMFileResult
	if ctx == nil {
		ctx = context.Background()
	}
	rel, ok := station.GuestFilePath(q.Guest, put)
	if !ok || put && !station.ValidSharedPath(q.Path) || !put && q.Path != "" {
		return result, os.ErrInvalid
	}
	select {
	case f.lane <- struct{}{}:
		defer func() { <-f.lane }()
	case <-ctx.Done():
		return result, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	srcRoot, srcPath := f.store.root, rel
	dstRoot, dstPath := f.desktop, "成果/"
	if put {
		srcRoot, srcPath = f.desktop, q.Path
		dstRoot, dstPath = f.store.root, rel
	} else {
		name, renamed := station.VMResultName(rel)
		dstPath += name
		result.Renamed = renamed
	}
	src, name, err := copyParent(srcRoot, srcPath, false)
	if err != nil {
		return result, err
	}
	defer src.Close()
	in, before, err := openCopySource(src, name)
	if err != nil {
		return result, err
	}
	defer in.Close()
	n := before.Size()
	if code, e := station.CheckFileSize(n, q.Yes); e != nil {
		return result, &vmproto.Error{Code: code, Msg: e.Error()}
	}
	if !put && f.quota >= 0 && n > f.quota-f.AddedBytes() {
		return result, &vmproto.Error{Code: "space", Msg: "算力站磁盘空间不足"}
	}
	dst, leaf, err := copyParent(dstRoot, dstPath, put)
	if err != nil {
		return result, err
	}
	defer dst.Close()
	var old os.FileInfo
	if put {
		old, err = dst.Lstat(leaf)
		if err != nil && !os.IsNotExist(err) || err == nil && !old.Mode().IsRegular() {
			return result, errors.New("目标不是普通文件")
		}
	}
	tmp, err := stageCopy(ctx, dst, in, n)
	if err != nil {
		return result, err
	}
	defer dst.Remove(tmp)
	// Serialize final checks and publication with project synchronization.
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	after, err := src.Lstat(name)
	if err != nil || !os.SameFile(before, after) || fileVersion(before) != fileVersion(after) {
		return result, errors.New("复制期间源文件已变化")
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	result.Bytes = n
	if put {
		// A concurrent project commit may have replaced the directory itself.
		current, _, e := copyParent(dstRoot, dstPath, false)
		if e != nil {
			return result, e
		}
		defer current.Close()
		a, ea := current.Stat(".")
		b, eb := dst.Stat(".")
		if ea != nil || eb != nil || !os.SameFile(a, b) {
			return result, errors.New("目标目录已变化")
		}
		if old == nil {
			err = dst.Link(tmp, leaf)
		} else {
			now, e := dst.Lstat(leaf)
			if e != nil || !os.SameFile(old, now) || fileVersion(now) != fileVersion(old) {
				return result, errors.New("目标已变化")
			}
			err = dst.Rename(tmp, leaf)
		}
		if err != nil {
			return result, err
		}
		result.Path = q.Guest
		return result, nil
	}
	for i := 0; i < 10000; i++ {
		if err = ctx.Err(); err != nil {
			return result, err
		}
		candidate := station.ResultCandidate(leaf, i)
		if err = dst.Link(tmp, candidate); os.IsExist(err) {
			continue
		}
		if err != nil {
			return result, err
		}
		result.Path = "成果/" + candidate
		result.Renamed = result.Renamed || i > 0
		f.mu.Lock()
		f.added += n
		f.mu.Unlock()
		return result, nil
	}
	return result, errors.New("找不到空闲的成果文件名")
}
