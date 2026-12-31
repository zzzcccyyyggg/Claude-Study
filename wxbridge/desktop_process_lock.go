package wxbridge

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// DesktopProcessLock is an operating-system backed single-instance lock for a
// desktop adapter. The lock is held by the open file handle and is released by
// Close or by the operating system when the process exits. It does not start,
// inspect, or authenticate a desktop client.
type DesktopProcessLock struct {
	mu     sync.Mutex
	file   *os.File
	path   string
	closed bool
}

var (
	ErrDesktopProcessBusy        = errors.New("desktop process lock already held")
	ErrDesktopProcessInput       = errors.New("invalid desktop process lock path")
	ErrDesktopProcessUnsafe      = errors.New("desktop process lock path is unsafe")
	ErrDesktopProcessUnsupported = errors.New("desktop process lock is unsupported on this platform")
)

// AcquireDesktopProcessLock opens path in an operator-controlled private
// directory and acquires an advisory OS lock. Unix uses flock and Windows uses
// LockFileEx. A stale lock file is harmless because ownership is the open
// handle, not the bytes left in the file.
func AcquireDesktopProcessLock(path string) (*DesktopProcessLock, error) {
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) || path == "." || filepath.Base(path) == string(filepath.Separator) {
		return nil, ErrDesktopProcessInput
	}
	for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
		info, err := os.Lstat(parent)
		if err != nil || !info.IsDir() || storeLink(info) {
			return nil, ErrDesktopProcessUnsafe
		}
		next := filepath.Dir(parent)
		if next == parent {
			break
		}
	}
	if info, err := os.Lstat(path); err == nil {
		if storeLink(info) || !info.Mode().IsRegular() {
			return nil, ErrDesktopProcessUnsafe
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, ErrDesktopProcessUnsafe
	}
	f, err := openDesktopProcessLock(path)
	if err != nil {
		return nil, err
	}
	return &DesktopProcessLock{file: f, path: path}, nil
}

// Path returns the normalized path used for this lock.
func (l *DesktopProcessLock) Path() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.path
}

// Close releases the OS lock. It is idempotent.
func (l *DesktopProcessLock) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}
