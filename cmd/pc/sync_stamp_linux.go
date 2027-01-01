package main

import (
	"os"
	"syscall"
)

func syncMetadataOf(_ *os.File, info os.FileInfo) (syncMetadata, error) {
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok || s.Nlink == 0 {
		return syncMetadata{}, errSyncChanged
	}
	return syncMetadata{key: syncFileKey{uint64(s.Dev), uint64(s.Ino)}, links: uint64(s.Nlink),
		mode: uint32(s.Mode), changeSec: int64(s.Ctim.Sec), changeNS: int64(s.Ctim.Nsec)}, nil
}
