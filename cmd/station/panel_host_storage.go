package main

import (
	"regexp"
	"strings"
	"unicode/utf16"

	"wscompute/workspace"
)

// Only -offline-panel demo uses this small fixture. The homes and data
// disk are read-only display examples, never added to the cleanup targets.
const panelStorageSample = `{
  "disk":{"freeMB":3600,"totalMB":20480},
  "aptBytes":536870912,"journalBytes":419430400,
  "dataDisks":[{"name":"vdb","sizeMB":32768}],
  "workspaces":{
    "ws01":{"entries":[{"kind":"directory","parent":"project","name":"示例资料","bytes":157286400}]},
    "ws02":{"entries":[{"kind":"directory","name":"收件示例","bytes":4194304}]}
  }
}`

type panelStorageDrive struct {
	Name   string `json:"name"`
	SizeMB *int64 `json:"sizeMB"`
}

type panelStorageScan struct {
	Disk      workspace.HostCleanDisk   `json:"disk"`
	Items     []workspace.HostCleanItem `json:"items"`
	Big       []workspace.HostCleanBig  `json:"big"`
	Homes     []workspace.HostCleanHome `json:"homes"`
	DataDisks []panelStorageDrive       `json:"dataDisks"`
	Partial   bool                      `json:"partial"`
}

var (
	storageItemID = regexp.MustCompile(`^(?:apt-cache|snap-old|journal|orca-debs|ws0[1-8]:(?:caches|old-bins|orca-old|orca-journal|tmp))$`)
	storageAreaID = regexp.MustCompile(`^ws0[1-8]$`)
	storageDrive  = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
)

func storageInteger(n int64) bool { return n >= 0 && n < 1<<53 }

func storageMB(n *int64) *int64 {
	if n == nil || !storageInteger(*n) {
		return nil
	}
	return n
}

// The panel counts UTF-16 code units. Avoid emitting half a surrogate pair
// when a non-BMP character straddles the boundary.
func storageText(s string) string {
	var text strings.Builder
	remaining := 200
	for _, r := range s {
		if r < 32 || r == 127 {
			continue
		}
		remaining -= utf16.RuneLen(r)
		if remaining < 0 {
			break
		}
		text.WriteRune(r)
	}
	return text.String()
}

// These are display labels from the synthetic inventory, never file paths
// to open. Keep the offline input's component restrictions on every host.
func storageRelative(s string) bool {
	if s == "" || strings.ContainsAny(s, "\\:") {
		return false
	}
	for part := range strings.SplitSeq(s, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
		if n > 300 || r < 32 || r == 127 {
			return false
		}
	}
	return true
}

// Match safeHostCleanScan for GET only. Keep the scan's order and never
// rewrite the inventory, CLI response, cleanup selections or history.
func panelStorageRead(scan workspace.HostCleanScan) panelStorageScan {
	disk := scan.Disk
	disk.FreeMB, disk.TotalMB = storageMB(disk.FreeMB), storageMB(disk.TotalMB)
	if !storageInteger(int64(disk.ThresholdMB)) {
		disk.ThresholdMB = 4000
	}
	out := panelStorageScan{
		Disk: disk, Partial: scan.Partial, Items: []workspace.HostCleanItem{},
		Big: []workspace.HostCleanBig{}, Homes: []workspace.HostCleanHome{}, DataDisks: []panelStorageDrive{},
	}
	for _, item := range scan.Items {
		if !storageItemID.MatchString(item.ID) || item.Group != "system" && item.Group != "workspace" {
			continue
		}
		if !storageAreaID.MatchString(item.WS) {
			item.WS = ""
		}
		item.Label, item.Skipped = storageText(item.Label), storageText(item.Skipped)
		item.Checked = item.Checked && item.Skipped == ""
		if !storageInteger(item.Bytes) {
			item.Bytes = 0
		}
		out.Items = append(out.Items, item)
		if len(out.Items) == 64 {
			break
		}
	}
	for _, item := range scan.Big {
		if !storageAreaID.MatchString(item.WS) || !storageRelative(item.Path) {
			continue
		}
		if !storageInteger(item.Bytes) {
			item.Bytes = 0
		}
		out.Big = append(out.Big, item)
		if len(out.Big) == 20 {
			break
		}
	}
	seen := map[string]bool{}
	for _, h := range scan.Homes {
		if storageAreaID.MatchString(h.WS) && storageInteger(h.Bytes) && !seen[h.WS] {
			seen[h.WS] = true
			out.Homes = append(out.Homes, h)
		}
	}
	for _, d := range scan.DataDisks {
		if storageDrive.MatchString(d.Name) {
			out.DataDisks = append(out.DataDisks, panelStorageDrive{d.Name, storageMB(&d.SizeMB)})
			if len(out.DataDisks) == 8 {
				break
			}
		}
	}
	return out
}
