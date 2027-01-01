//go:build linux || darwin || freebsd || dragonfly

package main

import (
	"math"
	"syscall"
)

func transferFree(path string) (int64, error) {
	var info syscall.Statfs_t
	if err := syscall.Statfs(path, &info); err != nil {
		return 0, err
	}
	if info.Bsize <= 0 || uint64(info.Bavail) > math.MaxInt64/uint64(info.Bsize) {
		return 0, syscall.EINVAL
	}
	return int64(info.Bavail) * int64(info.Bsize), nil
}
