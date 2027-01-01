package workspace

import (
	"os"
	"syscall"
	"testing"
)

// Creating a real Windows symbolic link can require a privilege unavailable
// to ordinary users. Exercise both reparse-point file attribute combinations
// independently of the live link test.
type offlineWindowsInfo struct {
	os.FileInfo
	attributes uint32
}

func (i offlineWindowsInfo) Sys() any {
	return &syscall.Win32FileAttributeData{FileAttributes: i.attributes}
}

func TestOfflineRootRejectsWindowsReparseAttributes(t *testing.T) {
	for _, attr := range []uint32{syscall.FILE_ATTRIBUTE_DIRECTORY, syscall.FILE_ATTRIBUTE_NORMAL} {
		if bridgeHomeLink(offlineWindowsInfo{attributes: attr}) ||
			!bridgeHomeLink(offlineWindowsInfo{attributes: attr | syscall.FILE_ATTRIBUTE_REPARSE_POINT}) {
			t.Fatal("unexpected handling of Windows reparse point", attr)
		}
	}
}
