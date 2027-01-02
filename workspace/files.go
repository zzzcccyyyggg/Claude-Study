package workspace

import (
	"maps"
	"slices"
	"strings"
)

// FileObservation contains only synthetic unit and listener observations.
// An installed unit and a working file channel are separate facts.
type FileObservation struct {
	Active    string `json:"active"`
	Sub       string `json:"sub"`
	Present   bool   `json:"present"`
	Listening bool   `json:"listening"`
}

type FileUnit struct {
	Name    string `json:"name"`
	Active  string `json:"active"`
	Sub     string `json:"sub"`
	Present bool   `json:"present"`
}

// FileGrant records only synthetic assignments.
// The model does not hold credentials or calculate identities from them.
type FileGrant struct {
	Fixture     int     `json:"fixture,omitempty"`
	Comment     string  `json:"comment"`
	Fingerprint *string `json:"fingerprint"`
}

type FileChannelStatus struct {
	Unit          FileUnit    `json:"unit"`
	OK            bool        `json:"ok"`
	Address       string      `json:"address"`
	Port          int         `json:"port"`
	User          string      `json:"user"`
	WorkspaceUser string      `json:"workspaceUser"`
	SyncDir       string      `json:"syncDir"`
	Keys          []FileGrant `json:"keys"`
	HostKey       *struct{}   `json:"hostKey"`
}

type FilesInfoResult struct {
	ID    string            `json:"id"`
	State string            `json:"state"`
	User  string            `json:"user,omitempty"`
	Files FileChannelStatus `json:"files"`
}
type FilesListResult struct {
	Workspaces []FilesInfoResult `json:"workspaces"`
}

// Present is optional. A record alone does not say whether this copy
// includes a service unit. Neither value establishes live reachability.
type fileUnitMetadata struct {
	Name    string `json:"name"`
	Present *bool  `json:"present,omitempty"`
}

// Static file-channel fields are derived from a validated record. Only the
// simulated manager attaches live service observations and synthetic grants.
type fileChannelMetadata struct {
	Unit          fileUnitMetadata `json:"unit"`
	Address       string           `json:"address"`
	Port          int              `json:"port"`
	User          string           `json:"user"`
	WorkspaceUser string           `json:"workspaceUser"`
	SyncDir       string           `json:"syncDir"`
}

func fileMetadata(rec Record) fileChannelMetadata {
	meta := fileChannelMetadata{
		Address: strings.TrimSuffix(rec.CIDR, ".0/24") + ".2", Port: 2222,
		User: rec.ID + "f", WorkspaceUser: rec.User, SyncDir: "data",
	}
	meta.Unit.Name = rec.ID + "-files.service"
	return meta
}

func fileObservation(u *unit) FileObservation {
	if !u.Components["files"] || u.State == "allocating" || u.State == "provisioning" {
		return FileObservation{}
	}
	if u.State == "running" && u.serviceLive && !u.pendingComponents["files"] {
		return FileObservation{Active: "active", Sub: "running", Present: true, Listening: true}
	}
	return FileObservation{Active: "inactive", Sub: "dead", Present: true}
}

// caller holds m.mu. Address and port are metadata of the simulated record.
func (m *Manager) fileSummary(u *unit, o FileObservation) FilesInfoResult {
	if o.Active == "" {
		o.Active = "unknown"
	}
	if o.Sub == "" {
		o.Sub = "unknown"
	}
	meta := fileMetadata(u.Record)
	state := FileChannelStatus{
		Unit:    FileUnit{Name: meta.Unit.Name, Active: o.Active, Sub: o.Sub, Present: o.Present},
		OK:      o.Active == "active" && o.Sub == "running" && o.Listening,
		Address: meta.Address, Port: meta.Port,
		User: meta.User, WorkspaceUser: meta.WorkspaceUser, SyncDir: meta.SyncDir, Keys: []FileGrant{},
	}
	for _, n := range u.operatorGrants {
		state.Keys = append(state.Keys, FileGrant{Comment: "operator", Fixture: n})
	}
	for _, id := range slices.Sorted(maps.Keys(m.records)) {
		c := m.records[id]
		if !c.retired() && c.Target == u.ID && c.targetGeneration == u.generation && c.Xfer != nil && c.fileRegistered {
			state.Keys = append(state.Keys, FileGrant{Comment: "xfer-" + id})
		}
	}
	return FilesInfoResult{ID: u.ID, State: u.State, Files: state}
}

// FilesList describes every non-retired workspace in stable ID order.
// An allocating record is visible here but not yet eligible for FilesInfo.
func (m *Manager) FilesList() FilesListResult {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := FilesListResult{Workspaces: []FilesInfoResult{}}
	for _, id := range slices.Sorted(maps.Keys(m.records)) {
		u := m.records[id]
		if u.retired() {
			continue
		}
		item := m.fileSummary(u, fileObservation(u))
		item.User = u.User
		result.Workspaces = append(result.Workspaces, item)
	}
	return result
}

func (m *Manager) FilesInfo(id string) (FilesInfoResult, error) {
	return m.filesInfo(id, nil)
}

// FilesInfoObserved substitutes an explicit synthetic observation. It
// never changes the manager or grants access to a file channel.
func (m *Manager) FilesInfoObserved(id string, o FileObservation) (FilesInfoResult, error) {
	return m.filesInfo(id, &o)
}

func (m *Manager) filesInfo(id string, override *FileObservation) (FilesInfoResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u := m.records[id]
	if u == nil {
		return FilesInfoResult{}, ErrNotFound
	}
	if u.retired() || u.State == "allocating" {
		return FilesInfoResult{}, ErrState
	}
	obs := fileObservation(u)
	if override != nil {
		obs = *override
	}
	return m.fileSummary(u, obs), nil
}
