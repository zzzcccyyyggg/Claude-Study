package workspace

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// The three installation keys consumed by the offline host. A missing
// compute line never enables task execution on an imported installation.
type HostProfile struct {
	Comm, Private, Group, CommValid bool
	Compute, ComputeValid           bool
	MaxStations                     int
}

func ParseHostProfile(data []byte) (HostProfile, error) {
	f := HostProfile{Comm: true, Private: true, Group: true, CommValid: true, ComputeValid: true, MaxStations: 3}
	if len(data) > 4096 || !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return HostProfile{}, ErrInvalid
	}
	vals := map[string][]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimLeft(line, " \t")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimRight(k, " \t")
		if !ok || k != "COMM" && k != "COMPUTE" && k != "COMPUTE_STATIONS" {
			return HostProfile{}, ErrInvalid
		}
		vals[k] = append(vals[k], strings.TrimSpace(v))
	}
	if options := vals["COMM"]; len(options) > 0 {
		f.Comm, f.Private, f.Group = false, false, false
		f.CommValid = len(options) == 1
		if f.CommValid && options[0] != "off" {
			for _, p := range strings.Split(options[0], ",") {
				switch strings.TrimSpace(p) {
				case "private":
					f.CommValid = f.CommValid && !f.Private
					f.Private = true
				case "group":
					f.CommValid = f.CommValid && !f.Group
					f.Group = true
				default:
					f.CommValid = false
				}
			}
			f.Comm = f.CommValid
			if !f.CommValid {
				f.Private, f.Group = false, false
			}
		}
	}
	if options := vals["COMPUTE"]; len(options) > 0 {
		for _, option := range options {
			for _, part := range strings.Split(option, ",") {
				if v := strings.TrimSpace(part); v == "script" || v == "native" {
					return HostProfile{}, ErrDenied
				}
			}
		}
		f.ComputeValid = len(options) == 1 && (options[0] == "task" || options[0] == "off")
		f.Compute = f.ComputeValid && options[0] == "task"
	}
	if options := vals["COMPUTE_STATIONS"]; len(options) > 0 {
		f.MaxStations = 1
		if len(options) == 1 && (options[0] == "2" || options[0] == "3") {
			f.MaxStations = int(options[0][0] - '0')
		}
	}
	return f, nil
}

func (f HostProfile) LimitsText() []byte {
	var parts []string
	if f.Comm && f.Private {
		parts = append(parts, "private")
	}
	if f.Comm && f.Group {
		parts = append(parts, "group")
	}
	if len(parts) == 0 {
		parts = []string{"off"}
	}
	compute := "off"
	if f.Compute {
		compute = "task"
	}
	return fmt.Appendf(nil, "COMM=%s\nCOMPUTE=%s\nCOMPUTE_STATIONS=%d\n", strings.Join(parts, ","), compute, f.MaxStations)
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
	m.features = Features{Comm: f.Comm, Private: f.Private, Group: f.Group}
	m.profile = f
	return f, nil
}

func ValidHostDisplayName(s string) bool { return validDisplay(s) }
