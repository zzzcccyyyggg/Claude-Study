package vmagent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"time"
)

const (
	aptRecordDir  = ".wscompute-apt"
	aptRecordFile = "state.json"
)

func aptSubdir(parent *os.Root, name string, mask os.FileMode) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || !toolOwner(info) || info.Mode().Perm()&mask != 0 {
		return nil, os.ErrPermission
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	current, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, current) || !toolOwner(current) || current.Mode().Perm()&mask != 0 {
		dir.Close()
		return nil, os.ErrPermission
	}
	return dir, nil
}

func aptPrivateFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0 && toolFileOwner(info)
}

func aptFileUnchanged(dir *os.Root, name string, before os.FileInfo) bool {
	current, err := dir.Lstat(name)
	if before == nil {
		return os.IsNotExist(err)
	}
	return err == nil && aptPrivateFile(current) && sameToolFile(before, current)
}

// The lock has its own file description per invocation. Closing it releases
// flock. Never unlink it: waiters may already have the same inode open.
func lockAPTRecords(ctx context.Context, dir *os.Root) (*os.File, error) {
	info, err := dir.Lstat("lock")
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if info != nil && !aptPrivateFile(info) {
		return nil, os.ErrPermission
	}
	f, err := dir.OpenFile("lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil || !aptPrivateFile(opened) || info != nil && !os.SameFile(info, opened) {
		f.Close()
		return nil, os.ErrPermission
	}
	retry := time.NewTicker(150 * time.Millisecond)
	defer retry.Stop()
	for ctx.Err() == nil {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			if aptFileUnchanged(dir, "lock", opened) {
				return f, nil
			}
			f.Close()
			return nil, os.ErrPermission
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
		case <-retry.C:
		}
	}
	f.Close()
	return nil, ctx.Err()
}

func readAPTRecord(dir *os.Root, name string) ([]byte, os.FileInfo, error) {
	info, err := dir.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !aptPrivateFile(info) || info.Size() > maxToolFile {
		return nil, nil, os.ErrPermission
	}
	f, err := dir.OpenFile(name, toolReadFlags, 0)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !sameToolFile(info, opened) {
		return nil, nil, os.ErrPermission
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxToolFile+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(raw)) != info.Size() || !aptFileUnchanged(dir, name, info) {
		return nil, nil, os.ErrPermission
	}
	return raw, info, nil
}

// Commit one complete event before removing its source. A crash between
// rename and unlink replays the same idempotent set operations next time.
func saveAPTRecord(ctx context.Context, dir *os.Root, state aptState, before os.FileInfo) (os.FileInfo, error) {
	data, err := json.Marshal(state)
	if err != nil || len(data)+1 > maxToolFile {
		return nil, errAPTRecord
	}
	tmp := ".state-" + rand.Text()
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	defer dir.Remove(tmp)
	created, err := f.Stat()
	if err == nil {
		_, err = f.Write(append(data, '\n'))
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close(), ctx.Err()); err != nil {
		return nil, err
	}
	current, err := dir.Lstat(tmp)
	if err != nil || !aptPrivateFile(current) || !os.SameFile(created, current) ||
		!aptFileUnchanged(dir, aptRecordFile, before) {
		return nil, os.ErrPermission
	}
	if err = dir.Rename(tmp, aptRecordFile); err != nil {
		return nil, err
	}
	published, err := dir.Lstat(aptRecordFile)
	if err != nil || !aptPrivateFile(published) || !os.SameFile(created, published) {
		return nil, os.ErrPermission
	}
	return published, nil
}

func recoverOfflineAPT(ctx context.Context, guest *os.Root) (aptState, error) {
	var empty aptState
	if err := validateToolRoot(guest); err != nil {
		return empty, err
	}
	// guest represents a disposable filesystem tree, never the OS root.
	if st, err := guest.Stat("."); err != nil || st.Mode().Perm()&0077 != 0 {
		return empty, os.ErrPermission
	}
	home, err := aptSubdir(guest, "home", 0022)
	if err != nil {
		return empty, err
	}
	defer home.Close()
	if err := home.Mkdir(aptRecordDir, 0700); err != nil && !os.IsExist(err) {
		return empty, err
	}
	dir, err := aptSubdir(home, aptRecordDir, 0077)
	if err != nil {
		return empty, err
	}
	defer dir.Close()
	lock, err := lockAPTRecords(ctx, dir)
	if err != nil {
		return empty, err
	}
	defer lock.Close()
	parent, err := dir.Open(".")
	if err != nil {
		return empty, err
	}
	defer parent.Close()
	opened, err := parent.Stat()
	current, check := home.Lstat(aptRecordDir)
	if err != nil || check != nil || !os.SameFile(opened, current) || !toolOwner(current) ||
		current.Mode().Perm()&0077 != 0 {
		return empty, os.ErrPermission
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	var state aptState
	raw, previous, err := readAPTRecord(dir, aptRecordFile)
	if err == nil {
		state, err = DecodeAPTState(raw)
	} else if os.IsNotExist(err) {
		err = nil
	}
	if err != nil {
		return empty, err
	}
	// fs.ReadDir sorts names like the original filepath.Glob("root-apt-*").
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return empty, err
	}
	for _, item := range entries {
		name := item.Name()
		if !strings.HasPrefix(name, "root-apt-") {
			continue
		}
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		raw, event, err := readAPTRecord(dir, name)
		if err != nil {
			return empty, err
		}
		if err := state.applyOwnerEvent(raw); err != nil {
			return empty, err
		}
		if !aptFileUnchanged(dir, name, event) {
			return empty, os.ErrPermission
		}
		previous, err = saveAPTRecord(ctx, dir, state, previous)
		if err != nil {
			return empty, err
		}
		if err = parent.Sync(); err != nil {
			return empty, err
		}
		if err = ctx.Err(); err != nil {
			return empty, err
		}
		if !aptFileUnchanged(dir, name, event) {
			return empty, os.ErrPermission
		}
		if err = dir.Remove(name); err != nil && !os.IsNotExist(err) {
			return empty, err
		}
	}
	return state, nil
}
