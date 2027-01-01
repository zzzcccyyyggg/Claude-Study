package workspace

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Installation settings shared with hoststatus.py and resources.py. Retain
// explicit zeroes without retaining arbitrary lines from the host file.
type installedNumber struct {
	seen bool
	n    int
}

type installedResources struct {
	running, shared, reserve installedNumber
	portsSet                 bool
	first                    int
	mask                     uint8
}

func (n *installedNumber) read(value string, digits, maximum int) bool {
	if n.seen || len(value) == 0 || len(value) > digits {
		return false
	}
	for _, ch := range value {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	num, err := strconv.Atoi(value)
	if err != nil || num > maximum {
		return false
	}
	n.seen, n.n = true, num
	return true
}

func (r *installedResources) addPort(value int) bool {
	offset := portIndex(value)
	if offset < 0 || r.first != 0 && value-offset != r.first {
		return false
	}
	r.first = value - offset
	r.mask |= 1 << offset
	return true
}

func (r *installedResources) readPorts(s string) bool {
	r.portsSet = true
	if strings.TrimSpace(s) == "" {
		return true
	}
	for token := range strings.SplitSeq(s, ",") {
		p, ok := commandPort(strings.TrimSpace(token))
		if !ok || !r.addPort(p) {
			return false
		}
	}
	return true
}

func (r installedResources) matchesGroup(group int) bool {
	return r.first == 0 || r.first == 6768+group*1000
}

func (r installedResources) ports() []int {
	var ports []int
	for i := range 8 {
		if r.mask&(1<<i) != 0 {
			ports = append(ports, r.first+i)
		}
	}
	return ports
}

func (r installedResources) text() []byte {
	var buf strings.Builder
	for _, field := range []struct {
		name  string
		value installedNumber
	}{
		{"MAX_RUNNING", r.running}, {"MAX_SHARED", r.shared}, {"HOST_RESERVE_MB", r.reserve},
	} {
		if field.value.seen {
			fmt.Fprintf(&buf, "%s=%d\n", field.name, field.value.n)
		}
	}
	if r.portsSet {
		buf.WriteString("RESERVED_PORTS=")
		for i, port := range r.ports() {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.WriteString(strconv.Itoa(port))
		}
		buf.WriteByte('\n')
	}
	return []byte(buf.String())
}

// Retain the strict three-key reader for old journals. Only known resource
// keys are split off here. Unknown keys and non-task tiers still fail.
func parseInstalledProfile(data []byte) (HostProfile, error) {
	if len(data) > 4096 || !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return HostProfile{}, ErrInvalid
	}
	var resources installedResources
	var options strings.Builder
	for line := range strings.SplitAfterSeq(string(data), "\n") {
		key, raw, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		key = strings.Trim(key, " \t")
		raw = strings.Trim(raw, " \t")
		var valid bool
		switch key {
		case "MAX_RUNNING":
			// hoststatus.py accepts ASCII whitespace for MAX_RUNNING.
			// MAX_SHARED and HOST_RESERVE_MB allow only space and tab.
			valid = resources.running.read(strings.Trim(raw, " \t\r\v\f"), 2, 99)
		case "MAX_SHARED":
			valid = resources.shared.read(raw, 2, 8)
		case "HOST_RESERVE_MB":
			valid = resources.reserve.read(raw, 5, 65536)
		case "RESERVED_PORTS":
			valid = resources.readPorts(raw)
		default:
			options.WriteString(line)
			continue
		}
		if !ok || !valid {
			return HostProfile{}, ErrInvalid
		}
	}
	f, err := ParseHostProfile([]byte(options.String()))
	if err != nil {
		return HostProfile{}, err
	}
	f.resources = resources
	return f, nil
}

// LoadInstalledProfile is used for a fresh, local host snapshot. Existing
// workspaces are not stopped or moved. Future starts and new allocations
// consult the restored capacity together with the simulated machine limits.
func (m *Manager) LoadInstalledProfile(data []byte) (HostProfile, error) {
	f, err := parseInstalledProfile(data)
	if err != nil {
		return HostProfile{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r := f.resources
	if !r.matchesGroup(m.limits.PortGroup) ||
		m.profile.resources != (installedResources{}) && r != m.profile.resources {
		return HostProfile{}, ErrInvalid
	}
	if r.running.seen {
		m.limits.MaxRunning = min(8, r.running.n)
	}
	if r.shared.seen {
		m.limits.MaxShared = r.shared.n
	}
	if r.reserve.seen {
		m.limits.ReservedMB = r.reserve.n
	}
	if r.portsSet {
		m.limits.ReservedPorts = r.ports()
	}
	m.features = Features{Comm: f.Comm, Private: f.Private, Group: f.Group}
	m.profile = f
	return f, nil
}

// A compatibility poll changes features, never allocation settings. A
// feature-only observation keeps previously imported capacity. A full
// observation must agree with the saved subset, including explicit zeros.
func (m *Manager) ParseRefreshProfile(data []byte) (HostProfile, error) {
	f, err := parseInstalledProfile(data)
	if err != nil {
		return HostProfile{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if f.resources != (installedResources{}) && f.resources != m.profile.resources {
		return HostProfile{}, ErrInvalid
	}
	f.resources = m.profile.resources
	return f, nil
}
