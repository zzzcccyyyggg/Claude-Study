package vmagent

import (
	"io/fs"
	"syscall"
	"wscompute/internal/unix"
)

func fileVersion(info fs.FileInfo) projectVersion {
	st := info.Sys().(*syscall.Stat_t)
	v := projectVersion{device: uint64(st.Dev), inode: st.Ino, mode: st.Mode}
	if !info.IsDir() {
		v.size = st.Size
		v.change = unix.Timespec{Sec: int64(st.Ctim.Sec), Nsec: int64(st.Ctim.Nsec)}
	}
	return v
}
