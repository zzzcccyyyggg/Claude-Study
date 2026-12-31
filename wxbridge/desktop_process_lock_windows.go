//go:build windows

package wxbridge

import (
	"os"
	"syscall"
	"unsafe"
)

var desktopProcessLockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

func openDesktopProcessLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || storeLink(info) {
		_ = f.Close()
		return nil, ErrDesktopProcessUnsafe
	}
	const exclusiveFailImmediately = 3
	ol := syscall.Overlapped{Offset: 4096}
	ok, _, callErr := desktopProcessLockFileEx.Call(f.Fd(), exclusiveFailImmediately, 0, 1, 0, uintptr(unsafe.Pointer(&ol)))
	if ok == 0 {
		_ = f.Close()
		if callErr == syscall.Errno(33) {
			return nil, ErrDesktopProcessBusy
		}
		return nil, callErr
	}
	return f, nil
}
