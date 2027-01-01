//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

const (
	moveFileReplaceExisting = 0x00000001
	moveFileWriteThrough    = 0x00000008
)

var moveFileExW = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")

// replaceAtomic uses MoveFileExW with replacement enabled. os.Rename maps to
// MoveFileEx without this flag on Windows, which can fail after the first
// control update because control.json already exists.
func replaceAtomic(oldName, newName string) error {
	oldPtr, err := syscall.UTF16PtrFromString(oldName)
	if err != nil {
		return err
	}
	newPtr, err := syscall.UTF16PtrFromString(newName)
	if err != nil {
		return err
	}
	result, _, callErr := moveFileExW.Call(
		uintptr(unsafe.Pointer(oldPtr)),
		uintptr(unsafe.Pointer(newPtr)),
		moveFileReplaceExisting|moveFileWriteThrough,
	)
	if result == 0 {
		if callErr == syscall.Errno(0) {
			callErr = syscall.EINVAL
		}
		return callErr
	}
	return nil
}
