//go:build windows

package wxbridge

import (
	"os"
	"syscall"
	"unsafe"
)

const storeOpenFlags = 0

func storeLink(info os.FileInfo) bool {
	attr, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return !ok || attr.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func storePrivateFile(f *os.File, _ os.FileInfo) bool {
	var info syscall.ByHandleFileInformation
	return syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &info) == nil &&
		info.NumberOfLinks == 1 && info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT == 0
}

var storeLockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

func storeLock(f *os.File) error {
	// One byte beyond the marker. Closing the handle releases the lock,
	// including when the owner exits without closing the store.
	const exclusiveFailImmediately = 3
	ol := syscall.Overlapped{Offset: 4096}
	ok, _, err := storeLockFileEx.Call(f.Fd(), exclusiveFailImmediately, 0, 1, 0, uintptr(unsafe.Pointer(&ol)))
	if ok == 0 {
		if err == syscall.Errno(33) {
			return ErrStoreBusy
		}
		return err
	}
	return nil
}

// FlushFileBuffers is used on each regular file. Windows has no portable
// equivalent of fsync on a directory handle.
func storeSyncDir(r *os.Root) error                { return nil }
func storePrivateDir(f *os.File, fresh bool) error { return nil }
