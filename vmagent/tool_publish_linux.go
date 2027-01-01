//go:build linux && (amd64 || arm64)

package vmagent

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

// atomicToolPublish receives two validated basenames under an anchored,
// private tools directory. Keep the descriptor alive across renameat2.
// Linux syscall numbers follow the amd64 and arm64 syscall tables.
func atomicToolPublish(root *os.Root, stage, target string, hadOld bool) (bool, error) {
	if !validToolChild(stage) || !validToolChild(target) || stage == target {
		return true, os.ErrInvalid
	}
	dir, err := root.Open(".")
	if err != nil {
		return true, err
	}
	defer dir.Close()
	oldName, err := syscall.BytePtrFromString(stage)
	if err != nil {
		return true, err
	}
	newName, err := syscall.BytePtrFromString(target)
	if err != nil {
		return true, err
	}
	number := uintptr(316)
	if runtime.GOARCH == "arm64" {
		number = 276
	}
	flags := uintptr(1) // RENAME_NOREPLACE for a first installation.
	if hadOld {
		flags = 2
	} // RENAME_EXCHANGE for an upgrade.
	fd := dir.Fd()
	_, _, errno := syscall.Syscall6(number, fd, uintptr(unsafe.Pointer(oldName)), fd, uintptr(unsafe.Pointer(newName)), flags, 0)
	runtime.KeepAlive(dir)
	if errno != 0 {
		return true, os.NewSyscallError("renameat2", errno)
	}
	// From this point the new tree is visible. The staging name, if it
	// still exists, refers only to the retired version.
	err = dir.Sync()
	if hadOld {
		err = errors.Join(err, root.RemoveAll(stage))
	}
	return true, err
}
