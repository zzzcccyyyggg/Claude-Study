package workspace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Entries describe disjoint synthetic observations; sizes are allocated bytes.
type HostCleanInput struct {
	Disk          *HostCleanRoot                `json:"disk,omitempty"`
	DataDisks     []HostCleanDrive              `json:"dataDisks,omitempty"`
	AptBytes      int64                         `json:"aptBytes,omitempty"`
	AptBusy       bool                          `json:"aptBusy,omitempty"`
	SnapAvailable bool                          `json:"snapAvailable,omitempty"`
	Snaps         []HostCleanSnap               `json:"snaps,omitempty"`
	JournalBytes  int64                         `json:"journalBytes,omitempty"`
	JournalFailed bool                          `json:"journalFailed,omitempty"`
	Packages      []HostCleanPackage            `json:"packages,omitempty"`
	Updating      bool                          `json:"updating,omitempty"`
	Workspaces    map[string]HostCleanWorkspace `json:"workspaces,omitempty"`
	Partial       bool                          `json:"partial,omitempty"`
	Busy          bool                          `json:"busy,omitempty"`
}
type HostCleanRoot struct {
	FreeMB  int64 `json:"freeMB"`
	TotalMB int64 `json:"totalMB"`
}
type HostCleanDrive struct {
	Name          string `json:"name"`
	SizeMB        int64  `json:"sizeMB"`
	Mounted       bool   `json:"mounted,omitempty"`
	Swap          bool   `json:"swap,omitempty"`
	PartitionUsed bool   `json:"partitionUsed,omitempty"`
}
type HostCleanSnap struct {
	Name     string `json:"name"`
	Revision string `json:"revision"`
	Disabled bool   `json:"disabled,omitempty"`
	Bytes    int64  `json:"bytes"`
	Stuck    bool   `json:"stuck,omitempty"`
}
type HostCleanPackage struct {
	Name       string `json:"name"`
	Bytes      int64  `json:"bytes"`
	OtherOwner bool   `json:"otherOwner,omitempty"`
	Irregular  bool   `json:"irregular,omitempty"`
	Stuck      bool   `json:"stuck,omitempty"`
}

var (
	wholeDrive = regexp.MustCompile(`^(?:sd[a-z]{1,2}|vd[a-z]{1,2}|xvd[a-z]{1,2}|nvme[0-9]{1,2}n[0-9]{1,2})$`)
	snapName   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	snapRev    = regexp.MustCompile(`^[0-9]{1,12}$`)
	cleanDeb   = regexp.MustCompile(`^orca-ide_[0-9A-Za-z.+~-]{1,60}_(?:amd64|arm64)\.deb$`)
)

func cleanLabel(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 256 && !strings.ContainsAny(name, "/\\:") && strings.IndexFunc(name, unicode.IsControl) < 0
}
func decodeHostClean(raw []byte, q *HostCleanInput, live map[string]bool) bool {
	if len(raw) > 256<<10 || !utf8.Valid(raw) || !json.Valid(raw) || bytes.TrimSpace(raw)[0] != '{' {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(q) != nil {
		return false
	}
	if r := q.Disk; r != nil && (r.FreeMB < 0 || r.TotalMB < r.FreeMB || r.TotalMB > 1<<40) {
		return false
	}
	// Keep even the total of all supplied entries safely representable.
	budget := int64(1 << 60)
	accept := func(n int64) bool {
		if n < 0 || n > budget {
			return false
		}
		budget -= n
		return true
	}
	if !accept(q.AptBytes) || !accept(q.JournalBytes) {
		return false
	}
	seen := map[string]bool{}
	for _, v := range q.DataDisks {
		if v.SizeMB < 0 || v.SizeMB > 1<<40 || !cleanLabel(v.Name) || seen[v.Name] {
			return false
		}
		seen[v.Name] = true
	}
	for _, v := range q.Snaps {
		if !accept(v.Bytes) || !cleanLabel(v.Name) || !cleanLabel(v.Revision) {
			return false
		}
	}
	for _, v := range q.Packages {
		if !accept(v.Bytes) || !cleanLabel(v.Name) {
			return false
		}
	}
	for key, w := range q.Workspaces {
		if !live[key] || !w.valid(accept) {
			return false
		}
	}
	return true
}

func (v HostCleanSnap) candidate() bool {
	return v.Disabled && snapName.MatchString(v.Name) && snapRev.MatchString(v.Revision)
}
func (v HostCleanPackage) candidate() bool {
	return !v.Irregular && !v.OtherOwner && cleanDeb.MatchString(v.Name)
}

const updateInProgress = "Orca 正在更新，等它装完再清"

func (q *HostCleanInput) describeSystem(out *HostCleanScan) {
	out.add("apt-cache", "apt 下载的安装包缓存", q.AptBytes, "")
	var snapBytes, packages int64
	names := map[string]bool{}
	for _, v := range q.Snaps {
		if v.candidate() {
			snapBytes += v.Bytes
			names[v.Name] = true
		}
	}
	out.add("snap-old", "snap 停用的旧版本（"+strings.Join(slices.Sorted(maps.Keys(names)), "、")+"），以后只留 2 份", snapBytes, "")
	out.add("journal", "系统日志（压到 200 MB，以后最多 300 MB）", q.JournalBytes-journalKeep, "")
	for _, v := range q.Packages {
		if v.candidate() {
			packages += v.Bytes
		}
	}
	why := ""
	if q.Updating {
		why = updateInProgress
	}
	out.add("orca-debs", "「更新 Orca」下载的安装包（已经装好了）", packages, why)
	for _, d := range q.DataDisks {
		if d.SizeMB >= 1024 && wholeDrive.MatchString(d.Name) && !d.Mounted && !d.Swap && !d.PartitionUsed {
			out.DataDisks = append(out.DataDisks, HostCleanDataDisk{d.Name, d.SizeMB})
		}
	}
	slices.SortFunc(out.DataDisks, func(a, b HostCleanDataDisk) int { return strings.Compare(a.Name, b.Name) })
}

func (q *HostCleanInput) cleanSystem(id string) HostCleanResult {
	var freed int64
	why := ""
	switch id {
	case "apt-cache":
		if q.AptBusy {
			why = "apt 正被别的程序使用（或出错），这次没清"
		} else {
			freed = q.AptBytes
			q.AptBytes = 0
		}
	case "snap-old":
		left := 0
		q.Snaps = slices.DeleteFunc(q.Snaps, func(v HostCleanSnap) bool {
			if !v.candidate() {
				return false
			}
			if v.Stuck {
				left++
				return false
			}
			freed += v.Bytes
			return true
		})
		if left != 0 {
			why = fmt.Sprintf("有 %d 个旧版本没删掉（snap 可能正在更新）", left)
		}
	case "journal":
		if q.JournalFailed {
			why = "系统日志没压下来"
		} else if q.JournalBytes > journalKeep {
			freed = q.JournalBytes - journalKeep
			q.JournalBytes = journalKeep
		}
	case "orca-debs":
		if q.Updating {
			return cleanResult(id, 0, updateInProgress)
		}
		for i, v := range q.Packages {
			if !v.candidate() {
				continue
			}
			if v.Stuck {
				why = "有的安装包没删掉"
				continue
			}
			freed += v.Bytes
			q.Packages[i].Bytes = 0
		}
	}
	return cleanResult(id, freed, why)
}
