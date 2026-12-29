package workspace

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	cleanMiB        int64 = 1 << 20
	cleanThreshold        = 4000
	cleanMaxItems         = 64
	journalKeep           = 200 * cleanMiB
	oldTemporaryAge       = 3 * 24 * 60 * 60
)

// HostClean holds only a caller-supplied memory inventory and simulated policy
// flags. The zero value has an unobserved disk and no candidates.
type HostClean struct {
	mu                      sync.Mutex
	revision                uint64
	inventory               HostCleanInput
	remainder               int64
	snapLimit, journalLimit bool
}

type HostCleanDisk struct {
	FreeMB      *int64 `json:"freeMB"`
	TotalMB     *int64 `json:"totalMB"`
	ThresholdMB int    `json:"thresholdMB"`
}
type HostCleanItem struct {
	ID      string `json:"id"`
	Group   string `json:"group"`
	Label   string `json:"label"`
	Bytes   int64  `json:"bytes"`
	Checked bool   `json:"checked"`
	WS      string `json:"ws,omitempty"`
	Skipped string `json:"skipped,omitempty"`
}
type HostCleanBig struct {
	WS    string `json:"ws"`
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
}
type HostCleanHome struct {
	WS    string `json:"ws"`
	Bytes int64  `json:"bytes"`
}
type HostCleanDataDisk struct {
	Name   string `json:"name"`
	SizeMB int64  `json:"sizeMB"`
}
type HostCleanScan struct {
	Disk      HostCleanDisk       `json:"disk"`
	Items     []HostCleanItem     `json:"items"`
	Big       []HostCleanBig      `json:"big"`
	Homes     []HostCleanHome     `json:"homes"`
	DataDisks []HostCleanDataDisk `json:"dataDisks"`
	Partial   bool                `json:"partial"`
}
type HostCleanResult struct {
	ID     string `json:"id"`
	OK     bool   `json:"ok"`
	Bytes  int64  `json:"bytes"`
	Reason string `json:"reason,omitempty"`
}
type HostCleanRun struct {
	Before  HostCleanDisk     `json:"before"`
	After   HostCleanDisk     `json:"after"`
	Results []HostCleanResult `json:"results"`
	Skipped string            `json:"skipped,omitempty"`
}

func (h *HostClean) Revision() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.revision
}

func cleanInvalid(msg string) error { return &SetupError{2, "参数校验", msg} }

var systemCleanIDs = []string{"apt-cache", "snap-old", "journal", "orca-debs"}
var cleanItemPattern = regexp.MustCompile(`^(?:apt-cache|snap-old|journal|orca-debs|ws0[1-8]:(?:caches|old-bins|orca-old|orca-journal|tmp))$`)

func cleanRecords(records []Record) map[string]bool {
	live := map[string]bool{}
	for _, r := range records {
		if commandID(r.ID) && r.State != "destroyed" {
			live[r.ID] = true
		}
	}
	return live
}

// ParseHostCleanItems checks the entire selection before any item can change.
func ParseHostCleanItems(raw []byte, records []Record) ([]string, error) {
	bad := cleanInvalid("清理请求不合法")
	var obj map[string]json.RawMessage
	var items []json.RawMessage
	if len(raw) > 4096 || !utf8.Valid(raw) || json.Unmarshal(raw, &obj) != nil || len(obj) != 1 || json.Unmarshal(obj["items"], &items) != nil || len(items) < 1 || len(items) > cleanMaxItems {
		return nil, bad
	}
	known := cleanRecords(records)
	list := make([]string, len(items))
	seen := map[string]bool{}
	for i, item := range items {
		if json.Unmarshal(item, &list[i]) != nil {
			list[i] = string(item)
		}
		if seen[list[i]] {
			return nil, bad
		}
		seen[list[i]] = true
	}
	for _, id := range list {
		key, _, ws := strings.Cut(id, ":")
		if !cleanItemPattern.MatchString(id) || ws && !known[key] {
			return nil, cleanInvalid("清理项不对")
		}
	}
	return list, nil
}

func (h *HostClean) disk() HostCleanDisk {
	d := HostCleanDisk{ThresholdMB: cleanThreshold}
	if src := h.inventory.Disk; src != nil {
		free, total := src.FreeMB, src.TotalMB
		d.FreeMB, d.TotalMB = &free, &total
	}
	return d
}

func (h *HostClean) credit(n int64) {
	if d := h.inventory.Disk; d != nil {
		n += h.remainder
		d.FreeMB += n / cleanMiB
		h.remainder = n % cleanMiB
		if d.FreeMB >= d.TotalMB {
			d.FreeMB = d.TotalMB
			h.remainder = 0
		}
	}
}

func (h *HostClean) scan(live map[string]bool) HostCleanScan {
	s := HostCleanScan{Disk: h.disk(), Items: []HostCleanItem{}, Big: []HostCleanBig{}, Homes: []HostCleanHome{}, DataDisks: []HostCleanDataDisk{}, Partial: h.inventory.Partial}
	h.inventory.describeSystem(&s)
	for _, id := range slices.Sorted(maps.Keys(live)) {
		v, ok := h.inventory.Workspaces[id]
		if !ok || v.Unavailable {
			continue
		}
		v.describe(&s, id)
		if v.Partial {
			s.Partial = true
			break
		}
	}
	slices.SortStableFunc(s.Homes, func(a, b HostCleanHome) int { return compareCleanSize(a.Bytes, b.Bytes) })
	slices.SortStableFunc(s.Big, func(a, b HostCleanBig) int { return compareCleanSize(a.Bytes, b.Bytes) })
	if len(s.Big) > 10 {
		s.Big = s.Big[:10]
	}
	return s
}

func compareCleanSize(a, b int64) int {
	if a > b {
		return -1
	}
	if a < b {
		return 1
	}
	return 0
}

// Apply accepts no path, executable or cleanup callback. Scan without a
// fixture is read-only. A nonempty fixture is an atomic full replacement.
func (h *HostClean) Apply(action string, raw []byte, records []Record) (any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	trimmed := bytes.TrimSpace(raw)
	empty := len(raw) == 0 || len(trimmed) >= 2 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}' && len(bytes.TrimSpace(trimmed[1:len(trimmed)-1])) == 0
	var items []string
	switch action {
	case "scan":
		live := cleanRecords(records)
		if !empty {
			var q HostCleanInput
			if !decodeHostClean(raw, &q, live) {
				return nil, cleanInvalid("清理清单不合法")
			}
			if !reflect.DeepEqual(h.inventory, q) || h.remainder != 0 {
				h.inventory = q
				h.remainder = 0
				h.revision++
			}
		}
		return h.scan(live), nil
	case "run":
		var err error
		items, err = ParseHostCleanItems(raw, records)
		if err != nil {
			return nil, err
		}
	case "auto":
		if !empty {
			return nil, cleanInvalid("清理请求不合法")
		}
		items = systemCleanIDs
	default:
		return nil, cleanInvalid("参数不合法")
	}
	out := HostCleanRun{Before: h.disk(), After: h.disk(), Results: []HostCleanResult{}}
	if h.inventory.Busy {
		const reason = "已经有一次清理在进行"
		if action == "run" {
			return nil, &SetupError{5, "根分区清理", reason}
		}
		out.Skipped = reason
		return out, nil
	}
	changed := false
	for _, item := range items {
		var result HostCleanResult
		if id, kind, ok := strings.Cut(item, ":"); ok {
			w, exists := h.inventory.Workspaces[id]
			if !exists || w.Unavailable {
				result = cleanResult(item, 0, "读不了这一套的家目录")
			} else {
				count := len(w.Entries)
				var credit int64
				result, credit = w.clean(id, kind)
				if len(w.Entries) != count {
					changed = true
				}
				h.inventory.Workspaces[id] = w
				h.credit(credit)
			}
		} else {
			before := len(h.inventory.Snaps)
			result = h.inventory.cleanSystem(item)
			if len(h.inventory.Snaps) != before {
				changed = true
			}
			h.credit(result.Bytes)
			if item == "journal" && !h.journalLimit {
				h.journalLimit = true
				changed = true
			}
			if item == "snap-old" && !h.snapLimit && (h.inventory.SnapAvailable || before != 0) {
				h.snapLimit = true
				changed = true
			}
		}
		if result.Bytes > 0 {
			changed = true
		}
		out.Results = append(out.Results, result)
	}
	if changed {
		h.revision++
	}
	out.After = h.disk()
	return out, nil
}

func cleanResult(id string, n int64, reason string) HostCleanResult {
	return HostCleanResult{ID: id, OK: reason == "", Bytes: n, Reason: reason}
}

func (s *HostCleanScan) add(id, label string, n int64, why string) {
	if n <= 0 {
		return
	}
	item := HostCleanItem{ID: id, Group: "system", Label: label, Bytes: n, Checked: why == "", Skipped: why}
	if key, _, ok := strings.Cut(id, ":"); ok {
		item.WS = key
		item.Group = "workspace"
	}
	s.Items = append(s.Items, item)
}
