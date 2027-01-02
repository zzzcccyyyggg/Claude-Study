package workspace

import "os"

const offlineSystemUnits = "etc/systemd/system"

// The status command never exposes usernames or internal addresses. Keep
// file-channel coordinates that name an account confined to files-list.
type offlineRecordFiles struct {
	Unit    fileUnitMetadata `json:"unit"`
	Port    int              `json:"port"`
	SyncDir string           `json:"syncDir"`
}

func offlineStatusFilesFromUnits(units *os.Root, rec Record) *offlineRecordFiles {
	meta := offlineFileMetadata(units, rec)
	if meta.Unit.Present == nil {
		return nil
	}
	return &offlineRecordFiles{Unit: meta.Unit, Port: meta.Port, SyncDir: meta.SyncDir}
}

func offlineFileMetadata(units *os.Root, rec Record) fileChannelMetadata {
	meta := fileMetadata(rec)
	if units != nil {
		meta.Unit.Present = offlineRegularSample(units, meta.Unit.Name)
	}
	return meta
}
