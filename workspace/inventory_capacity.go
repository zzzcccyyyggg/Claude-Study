package workspace

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Nullable measurements preserve the difference between an explicit zero
// and an absent or malformed host observation.
type InventoryCapacity struct {
	MemAvailableMB   *int  `json:"memAvailableMB"`
	Running          int   `json:"running"`
	MaxRunning       *int  `json:"maxRunning"`
	SharedRunning    int   `json:"sharedRunning"`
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

var (
	inventoryMaxRunning    = regexp.MustCompile(`(?m)^\s*MAX_RUNNING\s*=\s*(\d{1,2})\s*$`)
	inventorySharedLine    = regexp.MustCompile(`(?m)^[ \t]*MAX_SHARED[ \t]*=`)
	inventoryMaxShared     = regexp.MustCompile(`(?m)^[ \t]*MAX_SHARED[ \t]*=[ \t]*(\d{1,2})[ \t]*$`)
	inventoryReserveLine   = regexp.MustCompile(`(?m)^[ \t]*HOST_RESERVE_MB[ \t]*=`)
	inventoryReserve       = regexp.MustCompile(`(?m)^[ \t]*HOST_RESERVE_MB[ \t]*=[ \t]*(\d{1,5})[ \t]*$`)
	inventoryReservedPorts = regexp.MustCompile(`(?m)^[ \t]*RESERVED_PORTS[ \t]*=([^\n]*)$`)
)

func inventoryNumber(n int) *int { return &n }

// The reference parses a decimal field after str.isdigit. Each contiguous
// Unicode decimal block contains one or more ordered sets of ten digits.
func memoryDecimal(c rune) rune {
	if c < 128 || !unicode.IsDigit(c) {
		return c
	}
	first := c
	for unicode.IsDigit(first - 1) {
		first--
	}
	return '0' + (c-first)%10
}

func measuredMB(text, field string) *int {
	for _, line := range inventoryLines(text) {
		if !strings.HasPrefix(line, field+":") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		if n, err := strconv.ParseUint(strings.Map(memoryDecimal, parts[1]), 10, 63); err == nil {
			return inventoryNumber(int(n / 1024))
		}
	}
	return nil
}

func inventoryReservations(text string, first int) ([]int, bool) {
	taken := map[int]bool{}
	for _, m := range inventoryReservedPorts.FindAllStringSubmatch(text, -1) {
		if strings.TrimSpace(m[1]) == "" {
			continue
		}
		for _, field := range strings.Split(m[1], ",") {
			port, ok := commandPort(strings.TrimSpace(field))
			if !ok || port < first || port >= first+8 {
				return []int{}, false
			}
			taken[port] = true
		}
	}
	return inventoryKeys(taken), true
}

func inventoryCapacity(s InventorySnapshot, records []Record, first int) (InventoryCapacity, bool) {
	c := InventoryCapacity{
		DefaultCPUs: 2, DefaultMemoryMB: 3072, MinMemoryMB: 1024,
		MemTotalMB: measuredMB(s.MemInfo, "MemTotal"), MemAvailableMB: measuredMB(s.MemInfo, "MemAvailable"),
	}
	if s.CPUCores > 0 {
		c.CPUCores = inventoryNumber(s.CPUCores)
	}
	if m := inventoryMaxRunning.FindStringSubmatch(s.Limits); m != nil {
		n, _ := strconv.Atoi(m[1])
		c.MaxRunning = inventoryNumber(n)
	}
	if !inventorySharedLine.MatchString(s.Limits) {
		c.MaxShared = inventoryNumber(1)
	} else if m := inventoryMaxShared.FindStringSubmatch(s.Limits); m != nil {
		if n, _ := strconv.Atoi(m[1]); n <= 8 {
			c.MaxShared = inventoryNumber(n)
		}
	}
	if !inventoryReserveLine.MatchString(s.Limits) {
		c.MemReserveMB = inventoryNumber(768)
	} else if m := inventoryReserve.FindAllStringSubmatch(s.Limits, 2); len(m) == 1 {
		if n, _ := strconv.Atoi(m[0][1]); n <= 65536 {
			c.MemReserveMB = inventoryNumber(n)
		}
	}
	if c.MemTotalMB != nil && c.MemReserveMB != nil {
		c.MemAllocatableMB = inventoryNumber(max(0, *c.MemTotalMB-*c.MemReserveMB))
	}

	// Live services count toward role totals. The memory commitment also
	// includes transitional records during a service restart, but excludes
	// shared communication workspaces and unknown service IDs.
	live := map[string]bool{}
	for _, line := range inventoryLines(s.Running) {
		cols := strings.Fields(line)
		if len(cols) == 0 {
			continue
		}
		if id, ok := strings.CutSuffix(cols[0], ".service"); ok && commandID(id) {
			live[id] = true
		}
	}
	byID := make(map[string]Record, len(records))
	for _, r := range records {
		byID[r.ID] = r
	}
	for id := range live {
		if byID[id].Role == Comm {
			c.SharedRunning++
		} else {
			c.Running++
		}
	}
	if records != nil {
		committed := 0
		for id, r := range byID {
			if r.Role == Comm || !live[id] && r.State != "running" && r.State != "starting" && r.State != "stopping" {
				continue
			}
			size := r.MemoryMB
			if size == 0 {
				size = c.DefaultMemoryMB
			}
			committed += size
		}
		c.MemCommittedMB = inventoryNumber(committed)
	}
	ports, valid := inventoryReservations(s.Limits, first)
	c.ReservedPorts = ports
	return c, valid
}

// HostInventory projects the existing, in-memory manager under one read lock.
// Its capacity uses the lab limits and observed service flags. The manager
// owns no external listener or declaration data.
func (m *Manager) HostInventory() (InventoryReport, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	l := m.limits
	// read_max_running reports the configured number. The local simulator
	// has only eight allocation slots, even when the file says 99.
	if running := m.profile.resources.running; running.seen && l.MaxRunning == min(8, running.n) {
		l.MaxRunning = running.n
	}
	s := InventorySnapshot{
		CPUCores: l.CPUs, PortGroup: l.PortGroup,
		Limits:  fmt.Sprintf("MAX_RUNNING=%d\nMAX_SHARED=%d\nHOST_RESERVE_MB=%d\n", l.MaxRunning, l.MaxShared, l.ReservedMB),
		MemInfo: fmt.Sprintf("MemTotal: %d kB\nMemAvailable: %d kB\n", l.MemoryMB*1024, l.AvailableMB*1024),
		Users:   strings.Join(l.UnavailableUsers, "\n"),
	}
	for _, p := range l.ReservedPorts {
		s.Limits += fmt.Sprintf("RESERVED_PORTS=%d\n", p)
	}
	records := make([]Record, 0, len(m.records))
	for _, u := range m.records {
		records = append(records, u.Record)
		if u.serviceLive {
			s.Running += u.ID + ".service\n"
		}
	}
	report, err := SummarizeInventory(s, records)
	if err != nil {
		return InventoryReport{}, err
	}
	report.extraIDs = append(report.extraIDs, l.UnavailableIDs...)
	return report, nil
}
