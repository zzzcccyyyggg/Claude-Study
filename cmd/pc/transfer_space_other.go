//go:build !linux && !darwin && !freebsd && !dragonfly && !windows

package main

import "errors"

func transferFree(string) (int64, error) {
	return 0, errors.New("本机无法核对下载剩余空间")
}
