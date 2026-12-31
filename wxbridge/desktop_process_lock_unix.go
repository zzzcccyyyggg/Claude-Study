//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package wxbridge

import (
	"errors"
	"os"
	"syscall"
)

func openDesktopProcessLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !storePrivateFile(f, info) {
		_ = f.Close()
		return nil, ErrDesktopProcessUnsafe
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrDesktopProcessBusy
		}
		return nil, err
	}
	return f, nil
}
