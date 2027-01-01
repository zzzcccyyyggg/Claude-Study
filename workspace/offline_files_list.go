package workspace

// files.py:files_list keeps allocating and disabled workspaces. A saved
// running state cannot establish that a file service is present or listening.
// The offline projection deliberately has no FileObservation or key fields.
type offlineFilesRow struct {
	ID    string              `json:"id"`
	State string              `json:"state"`
	User  string              `json:"user"`
	Files fileChannelMetadata `json:"files"`
}

type offlineFilesView struct {
	Scope      string            `json:"scope"`
	Workspaces []offlineFilesRow `json:"workspaces"`
}

// Manager.List returns the validated records in ID order.
func offlineFilesList(records []Record) offlineFilesView {
	out := offlineFilesView{
		Scope: "offline-record-only", Workspaces: make([]offlineFilesRow, 0, len(records)),
	}
	for _, rec := range records {
		if rec.State == "destroyed" || rec.State == "destroying" {
			continue
		}
		out.Workspaces = append(out.Workspaces, offlineFilesRow{
			ID: rec.ID, State: rec.State, User: rec.User, Files: fileMetadata(rec),
		})
	}
	return out
}
