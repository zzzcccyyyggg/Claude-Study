package workspace

import (
	"errors"
	"os"
	"runtime"
)

const offlineSystemUnits = "etc/systemd/system"

// The status command never exposes usernames or internal addresses. Keep
// file-channel coordinates that name an account confined to files-list.
type offlineRecordFiles struct {
	Unit    fileUnitMetadata `json:"unit"`
	Port    int              `json:"port"`
	SyncDir string           `json:"syncDir"`
}

func offlineStatusFiles(root *os.Root, rec Record) *offlineRecordFiles {
	dir, err := offlineDir(root, offlineSystemUnits, false)
	if err != nil {
		return nil
	}
	defer dir.Close()
	meta := offlineFileMetadata(dir, rec)
	if meta.Unit.Present == nil {
		return nil
	}
	return &offlineRecordFiles{Unit: meta.Unit, Port: meta.Port, SyncDir: meta.SyncDir}
}

func offlineFileMetadata(units *os.Root, rec Record) fileChannelMetadata {
	meta := fileMetadata(rec)
	if units != nil {
		meta.Unit.Present = offlineFileUnitPresent(units, meta.Unit.Name)
	}
	return meta
}

// files.status asks is_regular_file about a derived name only. Missing or
// non-regular entries in a supplied directory are a negative observation.
// Access failures and shared files provide no trusted sample. Never read
// the unit body or consult service state, grants, or user directories.
func offlineFileUnitPresent(dir *os.Root, name string) *bool {
	info, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return new(bool)
	}
	if err != nil {
		return nil
	}
	if !info.Mode().IsRegular() || bridgeHomeLink(info) {
		return new(bool)
	}
	var file *os.File
	if runtime.GOOS == "windows" {
		// On Unix Lstat already includes the link count. Windows needs
		// a handle to the same file. Only its metadata is consulted.
		file, err = dir.OpenFile(name, offlineReadFlags, 0)
		if err != nil {
			return nil
		}
		defer file.Close()
		opened, err := file.Stat()
		if err != nil || !opened.Mode().IsRegular() || bridgeHomeLink(opened) || !os.SameFile(info, opened) {
			return nil
		}
	}
	if !offlineSingleLink(file, info) {
		return nil
	}
	present := true
	return &present
}
