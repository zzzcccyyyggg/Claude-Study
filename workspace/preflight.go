package workspace

import "strings"

// PlatformCheck separates host compatibility from the version-only
// admission check used for a communication workspace.
type PlatformCheck struct {
	Version                 string
	Supported, Experimental bool
	CommVersionAllowed      bool
}

// CheckPlatform consumes a synthetic OS release document and machine name.
// It never reads the local environment or interprets shell syntax.
func CheckPlatform(release, machine string) PlatformCheck {
	var osID, version string
	var known bool
	for line := range strings.Lines(strings.ReplaceAll(release, "\r", "\n")) {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value = strings.Trim(strings.Trim(strings.TrimSpace(value), "\""), "'")
		switch strings.TrimSpace(key) {
		case "ID":
			osID = value
		case "VERSION_ID":
			version, known = value, true
		}
	}
	if osID != "ubuntu" {
		version, known = "", false
	}
	experimental := version == "24.04" || version == "26.04"
	return PlatformCheck{
		Version: version, Experimental: experimental,
		Supported:          machine == "x86_64" && (version == "22.04" || experimental),
		CommVersionAllowed: !known || version == "22.04",
	}
}

// CreateChecked adds explicit host admission before ordinary allocation.
// An unknown release passes the narrow version test but not host admission.
func (m *Manager) CreateChecked(q CreateRequest, release, machine string) (Record, error) {
	result := CheckPlatform(release, machine)
	if !result.Supported || q.Role == Comm && !result.CommVersionAllowed {
		return Record{}, ErrDenied
	}
	return m.Create(q)
}
