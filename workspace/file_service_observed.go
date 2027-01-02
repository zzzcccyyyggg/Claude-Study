package workspace

// FileServiceStatus is the part of files.status suitable for a lifecycle
// response. The service name is always derived from the workspace ID.
type FileServiceStatus struct {
	Unit FileUnit `json:"unit"`
	OK   bool     `json:"ok"`
}

// Accept a complete synthetic snapshot only. Keep arbitrary service output,
// file paths and free-form diagnostics out of management requests.
func parseFileService(raw []byte) *FileObservation {
	var o FileObservation
	fields, err := requestFields(raw, map[string]any{
		"active": &o.Active, "sub": &o.Sub, "present": &o.Present, "listening": &o.Listening,
	})
	if err != nil || len(fields) != 4 {
		return nil
	}
	switch {
	case o.running(), o.Active == "inactive" && o.Sub == "dead",
		o.Active == "failed" && o.Sub == "failed", o.Active == "unknown" && o.Sub == "unknown":
		return &o
	default:
		return nil
	}
}

func (o FileObservation) running() bool {
	return o.Active == "active" && o.Sub == "running"
}

func (o FileObservation) status(name string) FileServiceStatus {
	if o.Active == "" {
		o.Active = "unknown"
	}
	if o.Sub == "" {
		o.Sub = "unknown"
	}
	return FileServiceStatus{
		Unit: FileUnit{Name: name, Active: o.Active, Sub: o.Sub, Present: o.Present},
		OK:   o.running() && o.Listening,
	}
}

// HasFileServiceObservations reports a snapshot that requires event replay.
// A plain native record can only preserve the administrator's selection.
func (m *Manager) HasFileServiceObservations() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, u := range m.records {
		if u.fileService != nil {
			return true
		}
	}
	return false
}
