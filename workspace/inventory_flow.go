package workspace

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// InventorySource pairs synthetic command output with exit statuses. An absent
// status means success, so a successful empty result and a failed probe differ.
// The field names identify observations, never programs or host paths.
type InventorySource struct {
	InventorySnapshot
	ExitCodes map[string]int `json:"exitCodes,omitempty"`
}

// Keep null from silently turning into a successful, empty second inspection.
func (s *InventorySource) UnmarshalJSON(raw []byte) error {
	type plain InventorySource
	var v plain
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || d.Decode(&v) != nil {
		return ErrInvalid
	}
	*s = InventorySource(v)
	return nil
}

// InventoryFlow models two independent inspections. The first source also
// provides the CPU, memory and feature checks made before slot selection.
type InventoryFlow struct {
	Scans         []InventorySource `json:"scans"`
	UserLookup    []int             `json:"userLookup,omitempty"`
	OSRelease     string            `json:"osRelease,omitempty"`
	DefaultEgress bool              `json:"defaultEgress,omitempty"`
	DefaultWasSet bool              `json:"defaultWasSet,omitempty"`
}

// InventoryListener is a low-level parser result. Neither the raw row nor
// the address is copied into the public occupied-port report.
type InventoryListener struct {
	Address string
	Port    int
	Line    string
}

func (l InventoryListener) Wildcard() bool {
	switch l.Address {
	case "", "*", "0.0.0.0", "[::]", "::":
		return true
	}
	return false
}

func ParseInventoryListeners(text string) []InventoryListener {
	rows := []InventoryListener{}
	for _, line := range observationLines(text) {
		fields := strings.Fields(strings.ReplaceAll(line, "\x1f", " "))
		if len(fields) < 4 {
			continue
		}
		local := fields[3]
		i := strings.LastIndexByte(local, ':')
		if i < 0 {
			continue
		}
		port, err := strconv.ParseUint(strings.Map(memoryDecimal, local[i+1:]), 10, strconv.IntSize-1)
		if err == nil {
			rows = append(rows, InventoryListener{Address: local[:i], Port: int(port), Line: line})
		}
	}
	return rows
}

func observedListenPorts(text string, first int) []int {
	ports := map[int]bool{}
	for _, row := range ParseInventoryListeners(text) {
		if row.Port >= first && row.Port <= first+11 {
			ports[row.Port] = true
		}
	}
	return inventoryKeys(ports)
}

func inventoryFileText(text string) string {
	if len(text) <= ManagedReadLimit && utf8.ValidString(text) {
		return text
	}
	return managedText([]byte(text[:min(len(text), ManagedReadLimit)]))
}

// Apply splitlines only to line-oriented sources. Declaration expressions
// operate on the original file, not a normalized command transcript.
var inventoryBreaks = strings.NewReplacer("\v", "\n", "\f", "\n", "\x1c", "\n", "\x1d", "\n", "\x1e", "\n",
	"\u0085", "\n", "\u2028", "\n", "\u2029", "\n")

func inventorySourceManaged(text string) bool {
	for range 5 {
		line, rest := splitManagedLine(text)
		if trimManaged(line) == inventoryMarker {
			return true
		}
		if rest == "" {
			break
		}
		text = rest
	}
	return false
}

func (src InventorySource) snapshot() (InventorySnapshot, bool, error) {
	s := src.InventorySnapshot
	if s.PortGroup < 0 || s.PortGroup > 3 {
		return InventorySnapshot{}, false, ErrInvalid
	}
	s.NetNS = inventoryBreaks.Replace(s.NetNS)
	s.Links = inventoryBreaks.Replace(s.Links)
	s.Users = inventoryBreaks.Replace(inventoryFileText(s.Users))
	s.DirectoryUsers = inventoryBreaks.Replace(s.DirectoryUsers)
	s.MemInfo = inventoryBreaks.Replace(inventoryFileText(s.MemInfo))
	s.Limits = inventoryFileText(s.Limits)
	s.Running = inventoryBreaks.Replace(s.Running)
	names := inventoryNames(s.NetNS)
	failed := false
	for field, code := range src.ExitCodes {
		switch field {
		case "running":
			continue // read-only service totals never participate in allocate
		case "netns", "links", "addresses", "routes", "listeners", "directoryUsers":
		default:
			name, ok := strings.CutPrefix(field, "ns:")
			if !ok || !inventoryNamespace.MatchString(name) {
				return InventorySnapshot{}, false, ErrInvalid
			}
			if _, exists := slices.BinarySearch(names, name); !exists {
				continue // not present in the namespace enumeration
			}
		}
		failed = failed || code != 0
	}
	s.Declarations = slices.Clone(s.Declarations)
	seen := make(map[[2]string]bool)
	for i := range s.Declarations {
		d := &s.Declarations[i]
		key := [2]string{d.Kind, d.Name}
		if seen[key] || !slices.Contains([]string{"unit", "sbin", "bin"}, d.Kind) || !inventoryBasename(d.Name) {
			return InventorySnapshot{}, false, ErrInvalid
		}
		seen[key] = true
		d.Text = inventoryFileText(d.Text)
		if d.NonRegular || inventorySourceManaged(d.Text) {
			d.Text = ""
		}
	}
	// listdir sorts each directory; inventoryDeclarations groups by directory.
	slices.SortFunc(s.Declarations, func(a, b InventoryDeclaration) int { return cmp.Compare(a.Name, b.Name) })
	return s, failed, nil
}

func (src InventorySource) collect(records []Record) (InventoryReport, error) {
	s, failed, err := src.snapshot()
	if err != nil {
		return InventoryReport{}, err
	}
	report, err := summarizeInventory(s, records, observedListenPorts)
	// A read-only collection consumes stdout even on a nonzero exit. That
	// report is still unsafe to use as an allocation preview.
	report.failedInspection = failed
	return report, err
}

func (m *Manager) CollectInventory(src InventorySource) (InventoryReport, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if src.PortGroup != m.limits.PortGroup {
		return InventoryReport{}, ErrInvalid
	}
	records := make([]Record, 0, len(m.records))
	for _, u := range m.records {
		records = append(records, u.Record)
	}
	report, err := src.collect(records)
	if err != nil {
		return InventoryReport{}, err
	}
	report.extraIDs = append(report.extraIDs, m.limits.UnavailableIDs...)
	report.extraIDs = append(report.extraIDs, m.limits.UnavailableUsers...)
	report.extraPorts = slices.Clone(m.limits.ReservedPorts)
	return report, nil
}

// InventorySource assembles one consistent in-memory directory observation.
// Directory labels are unit/, sbin/ and bin/. The three optional text files
// are limits.conf, meminfo and users. Links, unreadable entries and unknown
// directories contribute nothing, and no backing file is opened.
func (m *ManagedFiles) InventorySource(src InventorySource) (InventorySource, error) {
	if m == nil || src.Limits != "" || src.MemInfo != "" || src.Users != "" || len(src.Declarations) != 0 {
		return InventorySource{}, ErrInvalid
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	src.NSListeners = maps.Clone(src.NSListeners)
	src.ExitCodes = maps.Clone(src.ExitCodes)
	src.Declarations = nil
	for _, name := range slices.Sorted(maps.Keys(m.entries)) {
		e := m.entries[name]
		if e.Kind != "file" || e.Unreadable {
			continue
		}
		text := func() string { return managedText(e.Data[:min(ManagedReadLimit, len(e.Data))]) }
		switch name {
		case "limits.conf":
			src.Limits = text()
		case "meminfo":
			src.MemInfo = text()
		case "users":
			src.Users = text()
		default:
			dir, leaf, nested := strings.Cut(name, "/")
			if nested && (dir == "unit" || dir == "sbin" || dir == "bin") && !m.entries[dir].Unreadable {
				src.Declarations = append(src.Declarations, InventoryDeclaration{Kind: dir, Name: leaf, Text: text()})
			}
		}
	}
	return src, nil
}

func (c InventoryCapacity) checkCreation(q CreateRequest) error {
	switch {
	case c.CPUCores == nil:
		return &AllocationError{3, "资源检查", "读不到整机的核数"}
	case q.CPUs > *c.CPUCores:
		return &AllocationError{3, "资源检查", "核数要在 1 到整机核数之间"}
	case c.MemTotalMB == nil:
		return &AllocationError{3, "资源检查", "读不到整机的内存"}
	case c.MemReserveMB == nil:
		return &AllocationError{3, "资源检查", "保留内存配置无效"}
	case q.MemoryMB < c.MinMemoryMB || q.MemoryMB > *c.MemAllocatableMB:
		return &AllocationError{3, "资源检查", "内存要在最小值和整机可分配量之间"}
	}
	return nil
}

func (m *Manager) AllocateInventoryJSON(raw []byte, flow InventoryFlow) (Record, error) {
	return m.createInventoryJSON(raw, flow, false)
}

func (m *Manager) CreateInventoryJSON(raw []byte, flow InventoryFlow) (Record, error) {
	return m.createInventoryJSON(raw, flow, true)
}

func (m *Manager) createInventoryJSON(raw []byte, flow InventoryFlow, provision bool) (Record, error) {
	q, err := decodeCreateJSON(raw)
	if err != nil {
		return Record{}, &AllocationError{2, "参数校验", "资源参数不合法"}
	}
	if len(flow.Scans) != 2 || len(flow.UserLookup) != 0 && len(flow.UserLookup) != 2 {
		return Record{}, ErrInvalid
	}
	obs := AllocationObservation{OSRelease: inventoryFileText(flow.OSRelease),
		DefaultEgress: flow.DefaultEgress, DefaultWasSet: flow.DefaultWasSet}
	for i, src := range flow.Scans {
		obs.Scans[i], obs.Failed[i], err = src.snapshot()
		if err != nil {
			return Record{}, err
		}
	}
	if len(flow.UserLookup) == 2 {
		obs.UserLookup = &[2]int{flow.UserLookup[0], flow.UserLookup[1]}
	}
	first := obs.Scans[0]
	capacity, _ := inventoryCapacity(first, nil, 6768+1000*first.PortGroup)
	obs.measured = &capacity
	return m.createObserved(q, provision, &obs)
}
