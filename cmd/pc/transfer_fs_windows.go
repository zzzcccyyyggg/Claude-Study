package main

import (
	"math"
	"os"
	"syscall"
	"unsafe"
)

const transferNoFollow = 0

var (
	transferSpaceEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")
	transferLockEx  = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")
)

func transferLink(info os.FileInfo) bool {
	if info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	attrs, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && attrs.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}
func ownedTransferFile(f *os.File) bool {
	var info syscall.ByHandleFileInformation
	return syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &info) == nil &&
		info.NumberOfLinks == 1 && info.FileAttributes&(syscall.FILE_ATTRIBUTE_REPARSE_POINT|syscall.FILE_ATTRIBUTE_DIRECTORY) == 0
}
func lockPartial(f *os.File) error {
	// Use a byte above the maximum transfer size, so ordinary read/write
	// operations through this handle never intersect the locked range.
	pos := syscall.Overlapped{OffsetHigh: 0x70000000}
	ok, _, err := transferLockEx.Call(f.Fd(), 3, 0, 1, 0, uintptr(unsafe.Pointer(&pos)))
	if ok == 0 {
		return err
	}
	return nil
}
func transferFree(path string) (int64, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var available uint64
	ok, _, callErr := transferSpaceEx.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&available)), 0, 0)
	if ok == 0 {
		return 0, callErr
	}
	return int64(min(available, math.MaxInt64)), nil
}
