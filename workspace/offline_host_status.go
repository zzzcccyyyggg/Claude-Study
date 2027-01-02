package workspace

import "unicode/utf8"

// Keep the wire type separate from HostStatusReport and InventoryCapacity.
// In particular, missing live service counts must not look like two zeros.
type offlineHostView struct {
	Scope        string              `json:"scope"`
	Capacity     offlineHostCapacity `json:"capacity"`
	Features     HostStatusFeatures  `json:"features"`
	CommPackages *offlineCommStatus  `json:"commPackages,omitempty"`
}

type offlineHostCapacity struct {
	MemAvailableMB   *int  `json:"memAvailableMB"`
	MaxRunning       *int  `json:"maxRunning"`
	MaxShared        *int  `json:"maxShared"`
	ReservedPorts    []int `json:"reservedPorts"`
	CPUCores         *int  `json:"cpuCores"`
	MemTotalMB       *int  `json:"memTotalMB"`
	MemReserveMB     *int  `json:"memReserveMB"`
	MemAllocatableMB *int  `json:"memAllocatableMB"`
	MemCommittedMB   *int  `json:"memCommittedMB"`
	DefaultCPUs      int   `json:"defaultCpus"`
	DefaultMemoryMB  int   `json:"defaultMemoryMB"`
	MinMemoryMB      int   `json:"minMemoryMB"`
}

// A copied manager config can identify the target group before migration.
// With no such sample, use the existing station export convention. Never
// infer an active group from a destroyed record or from reservations alone.
func (c *offlineControl) hostPortBase(records []Record) (int, error) {
	first := 6768 + 1000*c.manager.PortGroup()
	empty := true
	for _, r := range records {
		if r.State == "destroyed" {
			continue
		}
		if r.Port < first || r.Port >= first+8 {
			return 0, badGroup()
		}
		empty = false
	}
	if c.portGroup.supplied {
		configured := 6768 + 1000*c.portGroup.group
		// A separate sample cannot change a group's meaning in an indexed
		// export. On an ordinary copy a whole old group can await migration.
		if !empty && configured != first && !offlineMutable(c.root) {
			return 0, badGroup()
		}
		first = configured
	}
	if !empty || !c.portGroup.supplied && !inventoryReservedPorts.MatchString(c.limits) {
		return first, nil
	}
	// A v1 indexed export carries the group explicitly only when no live
	// inventory row can identify it. This hint never authorizes a write.
	raw, err := offlineOptional(c.root, "study", "host.json", ManagedReadLimit)
	if err != nil {
		return 0, badGroup()
	}
	if raw == nil {
		return first, nil
	}
	doc := stateObject(raw)
	var version, group int
	if !doc.read("version", &version) || version != 1 ||
		!doc.optional("empty_port_group", &group) || group < 0 || group > 3 ||
		c.portGroup.supplied && c.portGroup.group != group {
		return 0, badGroup()
	}
	return 6768 + 1000*group, nil
}

func (c *offlineControl) hostStatus(features HostFeatures) (offlineHostView, error) {
	records := c.manager.List()
	first, err := c.hostPortBase(records)
	if err != nil {
		return offlineHostView{}, err
	}
	// Only fixed relative samples in this copy. An unreadable observation
	// gives null, never the CPU or memory of the computer running this CLI.
	sample := func(name string) string {
		raw, err := offlineOptional(c.root, "proc", name, ManagedReadLimit)
		if err != nil || !utf8.Valid(raw) {
			return ""
		}
		return string(raw)
	}
	// No systemd observation: resources.committed_mb(records, running=()).
	// The original host-status displays invalid port reservations as [].
	capacity, _ := inventoryCapacity(InventorySnapshot{
		Limits: c.limits, CPUCores: offlineProcessors(sample("cpuinfo")), MemInfo: sample("meminfo"),
	}, records, first)
	return offlineHostView{
		Scope:        "offline-record-only",
		CommPackages: offlineCommPackages(c.root),
		Features: HostStatusFeatures{
			CommFeatures: features.Comm,
			Compute:      HostStatusCompute{ComputeFeatures: features.Compute, Stations: features.MaxStations},
		},
		Capacity: offlineHostCapacity{
			MemAvailableMB: capacity.MemAvailableMB, MaxRunning: capacity.MaxRunning,
			MaxShared: capacity.MaxShared, ReservedPorts: capacity.ReservedPorts,
			CPUCores: capacity.CPUCores, MemTotalMB: capacity.MemTotalMB,
			MemReserveMB: capacity.MemReserveMB, MemAllocatableMB: capacity.MemAllocatableMB,
			MemCommittedMB: capacity.MemCommittedMB, DefaultCPUs: capacity.DefaultCPUs,
			DefaultMemoryMB: capacity.DefaultMemoryMB, MinMemoryMB: capacity.MinMemoryMB,
		},
	}, nil
}
