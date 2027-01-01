package workspace

import (
	"strings"
	"unicode/utf8"
)

// The three installation keys consumed by the offline host. A missing
// compute line never enables task execution on an imported installation.
type HostProfile struct {
	Comm, Private, Group, CommValid bool
	Compute, ComputeValid           bool
	MaxStations                     int
	resources                       installedResources
}

// ParseHostProfile accepts only the original bounded, fixed-task transport.
// The full installation file can be inspected with ParseHostFeatures.
func ParseHostProfile(data []byte) (HostProfile, error) {
	if len(data) > 4096 || !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return HostProfile{}, ErrInvalid
	}
	text := string(data)
	denied := false
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimLeft(line, " \t")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimRight(k, " \t")
		if !ok || k != "COMM" && k != "COMPUTE" && k != "COMPUTE_STATIONS" {
			return HostProfile{}, ErrInvalid
		}
		if k == "COMPUTE" {
			// Check every occurrence, including duplicate or malformed rows.
			for part := range strings.SplitSeq(v, ",") {
				if name := strings.TrimSpace(part); name == "script" || name == "native" {
					denied = true
				}
			}
		}
	}
	if denied {
		return HostProfile{}, ErrDenied
	}
	// Keep the historical Go whitespace rules for replay of existing seeds.
	f := scanFeatureLines(text).parse(strings.TrimSpace)
	return HostProfile{Comm: f.Comm.Comm, Private: f.Comm.Private, Group: f.Comm.Group, CommValid: f.Comm.Valid,
		Compute: f.Compute.Enabled, ComputeValid: f.Compute.Valid, MaxStations: f.MaxStations}, nil
}

func (f HostProfile) LimitsText() []byte {
	options := HostFeatures{
		Comm:        CommFeatures{Comm: f.Comm, Private: f.Private, Group: f.Group},
		Compute:     ComputeFeatures{Enabled: f.Compute, Tiers: []string{"task"}},
		MaxStations: f.MaxStations,
	}.LimitsText()
	return append(options, f.resources.text()...)
}

func (m *Manager) NativeLimits() []byte {
	m.mu.RLock()
	defer m.mu.RUnlock()
	f := m.profile
	f.Comm, f.Private, f.Group = m.features.Comm, m.features.Private, m.features.Group
	return f.LimitsText()
}

// Called on a new inventory before binding the first simulated station.
func (m *Manager) LoadHostProfile(data []byte) (HostProfile, error) {
	f, e := ParseHostProfile(data)
	if e != nil {
		return f, e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// A legacy loader cannot replace a previously restored allocation.
	if m.profile.resources != (installedResources{}) {
		return HostProfile{}, ErrInvalid
	}
	m.features = Features{Comm: f.Comm, Private: f.Private, Group: f.Group}
	m.profile = f
	return f, nil
}

func ValidHostDisplayName(s string) bool { return validDisplay(s) }
