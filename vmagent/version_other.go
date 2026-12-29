//go:build !linux

package vmagent

import (
	"io/fs"
	"wscompute/internal/unix"
)

// Non-Linux hosts are for replay tests. They do not expose Linux ctime.
func fileVersion(info fs.FileInfo) projectVersion {
	t := info.ModTime()
	return projectVersion{mode: uint32(info.Mode()), size: info.Size(), change: unix.Timespec{Sec: t.Unix(), Nsec: int64(t.Nanosecond())}}
}
