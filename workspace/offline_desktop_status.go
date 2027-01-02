package workspace

import "os"

// lifecycle._desktop_status without health, service state or listener data.
// The stored RDP choice survives a disabled desktop. Only the effective
// setting (rdpOn) depends on both choices.
type offlineDesktopView struct {
	Installed bool               `json:"installed"`
	On        bool               `json:"on"`
	RDPOn     bool               `json:"rdpOn"`
	Units     []fileUnitMetadata `json:"units"`
	NoVNC     struct {
		Deployed bool `json:"deployed"`
	} `json:"novnc"`
}

func offlineStatusDesktop(units *os.Root, rec Record, version int) *offlineDesktopView {
	// The caller has opened the copy's unit directory. Installation is
	// decided by _has_desktop, never by counting positive unit samples.
	if version < 1 {
		// _desktop_status returns an empty list without touching any of
		// these four paths, even if a previous setup left files behind.
		return &offlineDesktopView{Units: []fileUnitMetadata{}}
	}
	view := &offlineDesktopView{Installed: true, On: rec.Components["desktop"]}
	view.RDPOn = view.On && rec.Components["rdp"]
	// All four files can be absent in a valid sample. A shared file or
	// failed metadata check still makes the observation inconclusive.
	suffixes := [...]string{"-desktop.service", "-xrdp.service", "-rdp.service"}
	view.Units = make([]fileUnitMetadata, len(suffixes))
	for i, suffix := range suffixes {
		name := rec.ID + suffix
		present := offlineRegularSample(units, name)
		if present == nil {
			return nil
		}
		view.Units[i] = fileUnitMetadata{Name: name, Present: present}
	}
	deployed := offlineRegularSample(units, rec.ID+"-novnc.service")
	if deployed == nil {
		return nil
	}
	view.NoVNC.Deployed = *deployed
	return view
}
