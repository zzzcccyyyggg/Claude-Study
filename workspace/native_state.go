package workspace

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// nativeStateInfo preserves the original timestamps without associating a
// host clock with manager operations. Only exported native snapshots use it.
type nativeStateInfo struct {
	created, updated   string
	workBridgeDisabled bool
	machineFlag        bool
}

const nativeEpoch = "1970-01-01T00:00:00Z"

// LoadNativeState restores one complete synthetic v1 inventory. Binding
// takes place only after all IDs are known. No host resources are probed.
func LoadNativeState(raw []byte) (*Manager, error) {
	return loadNativeState(raw, false)
}

// LoadNativeStateV38 reproduces old journal inference, including ports
// retained on destroyed records before a migration.
func LoadNativeStateV38(raw []byte) (*Manager, error) {
	return loadNativeState(raw, true)
}

func loadNativeState(raw []byte, legacy bool) (*Manager, error) {
	m, _, err := decodeNativeUnits(raw, legacy)
	if err != nil || !m.nativeAssociations(true) {
		return nil, ErrInvalid
	}
	return m, nil
}

// This first pass checks individual records only. No associations are bound.
// The raw fields distinguish explicit channel settings from legacy defaults.
func decodeNativeUnits(raw []byte, legacy bool) (*Manager, stateFields, error) {
	if len(raw) > 512<<10 {
		return nil, nil, ErrInvalid
	}
	doc := stateObject(raw)
	var version int
	if len(doc) != 2 || !doc.read("version", &version) || version != 1 {
		return nil, nil, ErrInvalid
	}
	rows := stateObject(doc["workspaces"])
	if rows == nil || len(rows) > 8 {
		return nil, nil, ErrInvalid
	}
	m := New()
	group := -1
	for _, id := range slices.Sorted(maps.Keys(rows)) {
		u := loadNativeUnit(id, rows[id])
		if u == nil {
			return nil, nil, ErrInvalid
		}
		m.sequence++
		u.generation = m.sequence
		m.records[id] = u
		if !legacy && u.State == "destroyed" {
			continue
		}
		g := (u.Port - 6768) / 1000
		if group < 0 {
			group = g
		} else if group != g {
			group = 0
		}
	}
	if group >= 0 {
		m.limits.PortGroup = group
	}
	return m, rows, nil
}

// This pass never binds a target. Import and export require a current target
// for every communication zone, including when its channels are disabled.
func (m *Manager) validNativeRows(allowRetired func(comm, target *unit) bool) bool {
	users := map[string]bool{}
	ports := map[int]bool{}
	grants := map[string]int{}
	count := 0
	for _, u := range m.records {
		if users[u.User] || ports[u.Port] {
			return false
		}
		users[u.User], ports[u.Port] = true, true
		if !u.retired() {
			for _, p := range u.openPorts.request.Ports {
				count++
				if ports[p] || count > maxHostOpenPorts || OpenPortReservedReason(p, 0) != "" {
					return false
				}
				ports[p] = true
			}
		}
		if u.Role != Comm {
			continue
		}
		if !u.nativeNamesValid() {
			return false
		}
		target := m.records[u.Target]
		if target == nil || target.Role != Work ||
			target.retired() && (allowRetired == nil || !allowRetired(u, target)) {
			return false
		}
		if u.retired() && (u.Link.Enabled || u.Xfer.Enabled) {
			return false
		}
		if u.Xfer.Keyed {
			grants[u.Target]++
			if grants[u.Target] > fileGrantLimit {
				return false
			}
		}
	}
	return true
}

// On export also check that a recycled ID has not replaced a target.
// Only the freshly allocated manager is modified during import.
func (m *Manager) nativeAssociations(bind bool) bool {
	if !m.validNativeRows(nil) {
		return false
	}
	for _, u := range m.records {
		if u.Role != Comm {
			continue
		}
		target := m.records[u.Target]
		if !bind && target.generation != u.targetGeneration {
			return false
		}
		if bind {
			u.targetGeneration = target.generation
			u.fileRegistered = u.Xfer.Keyed
			u.forwarder = expectedForwarder(u, target)
		} else if u.fileRegistered != u.Xfer.Keyed || (!m.legacyOrcaReplay && u.forwarder != expectedForwarder(u, target)) {
			// Native seeds cannot encode an interrupted file registration
			// or a failed forwarder. Avoid changing permissions on import.
			return false
		}
	}
	return true
}

// NativeState writes original public fields only. The caller must persist
// and reapply the separate global feature profile before admitting work.
func (m *Manager) NativeState() ([]byte, error) {
	if m == nil {
		return nil, ErrInvalid
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.nativeAssociations(false) {
		return nil, ErrState
	}
	rows := map[string]any{}
	for id, u := range m.records {
		if u.serviceLive != (u.State == "running") {
			return nil, ErrState
		}
		rows[id] = u.nativeRecord()
	}
	return json.Marshal(map[string]any{"version": 1, "workspaces": rows})
}

// state.derive fixes both the names and the order. They never come from
// the input record's "units" field, including for a custom workspace user.
func nativeCoreUnits(id string) []string {
	return []string{id + "-net.service", id + ".service", id + "-proxy.service"}
}

func (u *unit) nativeRecord() map[string]any {
	id := u.ID
	network := fmt.Sprintf("10.200.%d.", id[3]-'1')
	created, updated := u.native.created, u.native.updated
	if created == "" {
		created = nativeEpoch
	}
	if updated == "" {
		updated = nativeEpoch
	}
	components := maps.Clone(u.Components)
	if u.Role == Work {
		components["wxbridge"] = !u.native.workBridgeDisabled
	}
	out := map[string]any{
		"id": id, "user": u.User, "home": "/home/" + u.User, "netns": id, "cidr": network + "0/24",
		"hostIp": network + "1", "nsIp": network + "2", "hostVeth": "veth-" + id,
		"units": nativeCoreUnits(id),
		"port":  u.Port, "cpus": u.CPUs, "memoryMB": u.MemoryMB, "state": u.State, "homeKept": u.HomeKept,
		"createdAt": created, "updatedAt": updated, "failedStep": nil, "setupVersion": u.setup.version,
		"setupMissing": append([]string{}, u.setup.missing...), "identity": nil, "components": components,
		"egressType": nil, "egressHost": nil, "egressPort": nil, "egressAuth": false,
		"egressMode": nil, "egressPick": nil, "egressPending": u.EgressPending,
		"role": u.Role, "target": nil, "contact": nil, "contacts": nil, "groups": nil, "link": u.Link, "xfer": u.Xfer,
		"openPorts": append([]int{}, u.openPorts.request.Ports...), "openPortNames": map[string]string{},
	}
	if len(u.openPorts.request.Names) > 0 {
		out["openPortNames"] = u.openPorts.request.Names
	}
	if u.setup.failureIndex == len(u.history) && u.setup.failedStep != "" {
		out["failedStep"] = u.setup.failedStep
	}
	if u.Role == Comm {
		out["target"], out["contact"], out["contacts"], out["groups"] = u.Target, u.Contact, u.Contacts, append([]Group{}, u.Groups...)
	}
	if v := u.locale.current; v.Configured {
		out["identity"] = map[string]any{"timezone": v.Timezone, "locale": v.Locale, "screen": v.Screen, "machineIdSet": u.native.machineFlag}
	}
	return out
}
