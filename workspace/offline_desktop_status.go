package workspace

import "os"

// lifecycle._desktop_status without health, service state or listener data.
// The stored RDP choice survives a disabled desktop. Only the effective
// setting (rdpOn) depends on both choices.
type offlineDesktopView struct {
	Installed bool                `json:"installed"`
	On        bool                `json:"on"`
	RDPOn     bool                `json:"rdpOn"`
	Units     [3]fileUnitMetadata `json:"units"`
	NoVNC     struct {
		Deployed bool `json:"deployed"`
	} `json:"novnc"`
}

func offlineStatusDesktop(units *os.Root, rec Record, version int) *offlineDesktopView {
	if version < 1 {
		return nil
	}
	view := &offlineDesktopView{Installed: true, On: rec.Components["desktop"]}
	view.RDPOn = view.On && rec.Components["rdp"]
	// A copy may only include file-channel units or units of other IDs.
	// Require a positive desktop sample and unambiguous observations of
	// the remaining derived names before adding this optional projection.
	sampled := false
	for i, suffix := range [...]string{"-desktop.service", "-xrdp.service", "-rdp.service"} {
		name := rec.ID + suffix
		present := offlineFileUnitPresent(units, name)
		if present == nil {
			return nil
		}
		view.Units[i] = fileUnitMetadata{Name: name, Present: present}
		sampled = sampled || *present
	}
	deployed := offlineFileUnitPresent(units, rec.ID+"-novnc.service")
	if deployed == nil || (!sampled && !*deployed) {
		return nil
	}
	view.NoVNC.Deployed = *deployed
	return view
}
