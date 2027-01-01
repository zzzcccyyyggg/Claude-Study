package main

import (
	"os"
	"syscall"
)

func syncMetadataOf(f *os.File, _ os.FileInfo) (syncMetadata, error) {
	var st syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &st); err != nil {
		return syncMetadata{}, err
	}
	if st.NumberOfLinks == 0 {
		return syncMetadata{}, errSyncChanged
	}
	return syncMetadata{
		key:   syncFileKey{uint64(st.VolumeSerialNumber), uint64(st.FileIndexHigh)<<32 | uint64(st.FileIndexLow)},
		links: uint64(st.NumberOfLinks),
	}, nil
}
