//go:build windows

package main

import (
	"os"
	"syscall"
)

func checkSingleLink(f *os.File) error {
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &info); err != nil {
		return err
	}
	if info.NumberOfLinks > 1 {
		return rpcFailure{"invalid_path", "hardlinked files are not permitted"}
	}
	return nil
}
