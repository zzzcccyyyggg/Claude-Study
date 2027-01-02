package wxbridge

import (
	"cmp"
	"fmt"
	"math/bits"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	archiveKeep       = 200
	archiveLifetime   = 30 * 24 * time.Hour
	housekeepingEvery = time.Hour
	diskLowMB         = 500
	diskReminderEvery = 12 * time.Hour
)

// ArchiveItem describes metadata in a synthetic store. Use a shared Store
// label when two roles refer to the same storage. Only regular files
// (Kind "file" or empty) in the three archive folders are eligible.
type ArchiveItem struct {
	Store    string    `json:"store,omitempty"`
	Folder   string    `json:"folder"`
	Name     string    `json:"name"`
	Kind     string    `json:"kind,omitempty"`
	Modified time.Time `json:"modified"`
}

type HousekeepingNotice struct {
	To   string `json:"to"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

type HousekeepingResult struct {
	Ran     bool                 `json:"ran"`
	Low     bool                 `json:"low"`
	Drop    []int                `json:"drop"`
	Notices []HousekeepingNotice `json:"notices"`
}

// FreeMB returns whole MiB accessible to an unprivileged user. Handle
// products larger than int64 bytes without wrapping a large disk to zero.
func FreeMB(availableBlocks, blockSize int64) (int64, bool) {
	if availableBlocks < 0 || blockSize <= 0 {
		return 0, false
	}
	hi, lo := bits.Mul64(uint64(availableBlocks), uint64(blockSize))
	if hi >= 1<<19 {
		return 0, false
	}
	return int64(hi<<44 | lo>>20), true
}

type archiveKey struct {
	store, folder, name string
}

// The reference compares floating-point modification timestamps. Two
// adjacent nanoseconds can compare equal at contemporary epoch values.
func archiveSeconds(t time.Time) float64 {
	return float64(t.Unix()) + float64(t.Nanosecond())/1e9
}

// PruneArchives returns indices into the original slice. No caller-owned
// metadata is changed. Ambiguous duplicate file names are left untouched.
func PruneArchives(wall time.Time, entries []ArchiveItem) []int {
	type folders map[string][]int
	stores := make(map[string]folders)
	var order []string
	count := make(map[archiveKey]int)
	for i, e := range entries {
		switch e.Folder {
		case "held", "outbox", "unsent":
		default:
			continue
		}
		if e.Name == "" || e.Name == "." || e.Name == ".." || strings.ContainsAny(e.Name, "/\\\x00") || !utf8.ValidString(e.Name) {
			continue
		}
		if stores[e.Store] == nil {
			stores[e.Store] = make(folders)
			order = append(order, e.Store)
		}
		count[archiveKey{e.Store, e.Folder, e.Name}]++
		if e.Kind == "" || e.Kind == "file" {
			stores[e.Store][e.Folder] = append(stores[e.Store][e.Folder], i)
		}
	}
	drop := []int{}
	now := archiveSeconds(wall)
	for _, store := range order {
		for _, folder := range []string{"held", "outbox", "unsent"} {
			rows := slices.DeleteFunc(stores[store][folder], func(i int) bool {
				return count[archiveKey{store, folder, entries[i].Name}] != 1
			})
			slices.SortFunc(rows, func(i, j int) int {
				if c := cmp.Compare(archiveSeconds(entries[i].Modified), archiveSeconds(entries[j].Modified)); c != 0 {
					return c
				}
				return cmp.Compare(entries[i].Name, entries[j].Name)
			})
			// Old entries and the excess after expiry form a single prefix.
			n := max(0, len(rows)-archiveKeep)
			for n < len(rows) && now-archiveSeconds(entries[rows[n]].Modified) > archiveLifetime.Seconds() {
				n++
			}
			drop = append(drop, rows[:n]...)
		}
	}
	return drop
}

// Housekeeper's zero value is ready for the first tick. Its two clocks are
// local to a single communication area and are reset by a new instance.
type Housekeeper struct {
	mu                sync.Mutex
	ran, told         bool
	checkedAt, toldAt time.Time
}

// Check uses the same synthetic clock for intervals and modification times.
func (h *Housekeeper) Check(now time.Time, force bool, freeMB *int64, contacts []string, entries []ArchiveItem) HousekeepingResult {
	return h.CheckAt(now, now, force, freeMB, contacts, entries)
}

// DiskNoticeText renders only an observed low-space reading. A directory
// import can validate a queued notice without taking a new disk sample.
func DiskNoticeText(freeMB int64) string {
	if freeMB < 0 || freeMB >= diskLowMB {
		return ""
	}
	return fmt.Sprintf("通讯区的磁盘快满了（还剩 %d MB）。满了以后微信收不了图片、微信桥存不下消息。请管理员清理一下：在通讯区桌面的微信里清掉聊天记录里的图片和文件缓存，或者给这台服务器腾出空间", freeMB)
}

// CheckAt separates the scheduler clock from wall time. Pass nil for an
// unavailable disk observation and only active private names as contacts.
// Force bypasses the scan interval but never bypasses the reminder limit.
func (h *Housekeeper) CheckAt(clock, wall time.Time, force bool, freeMB *int64, contacts []string, entries []ArchiveItem) HousekeepingResult {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !force && h.ran && clock.Sub(h.checkedAt) < housekeepingEvery {
		return HousekeepingResult{}
	}
	h.ran, h.checkedAt = true, clock
	out := HousekeepingResult{Ran: true, Drop: PruneArchives(wall, entries)}
	if freeMB == nil || *freeMB < 0 || *freeMB >= diskLowMB {
		return out
	}
	out.Low = true
	if h.told && clock.Sub(h.toldAt) < diskReminderEvery {
		return out
	}
	h.told, h.toldAt = true, clock
	text := DiskNoticeText(*freeMB)
	for _, contact := range contacts {
		if validLabel(contact) {
			out.Notices = append(out.Notices, HousekeepingNotice{To: contact, Kind: "notice", Text: text})
		}
	}
	return out
}
