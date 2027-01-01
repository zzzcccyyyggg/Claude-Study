//go:build !windows

package main

import (
	"os"
	"syscall"
)

func checkSingleLink(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		return rpcFailure{"invalid_path", "hardlinked files are not permitted"}
	}
	return nil
}
