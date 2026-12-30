package wxbridge

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// FileJournal remembers metadata only. Its owner serializes access, checks
// the current file grant and drops the whole journal on revocation.
type FileJournal struct {
	entries []fileEntry
}
type fileEntry struct {
	name, status string
	at           int64
	incoming     bool
}

var statusText = map[string]string{
	"queued": "排着发", "sent": "已发出", "failed": "没发出去", "unsure": "不确定发出去没有",
	"held": "拦下了", "offered": "等你 /取", "received": "已交给智能体", "not-received": "没收进来",
	"ambiguous": "分不清给谁，没发", "not-found": "out/ 里没有",
}

func (j *FileJournal) Record(now time.Time, incoming bool, name, status string) bool {
	if statusText[status] == "" || !VisibleOutputName(name) && (incoming || status != "not-found" || !NestedMissingLabel(name)) {
		return false
	}
	if len(j.entries) == 30 {
		j.entries = slices.Delete(j.entries, 0, 1)
	}
	j.entries = append(j.entries, fileEntry{name, status, now.Unix(), incoming})
	return true
}
func (j *FileJournal) Text(now time.Time) string {
	if j == nil || len(j.entries) == 0 {
		return "还没有收发过文件。智能体做出来的文件要放进工作区的 data/transfer/out/，才会发回来"
	}
	lines := []string{"最近收发的文件："}
	for i := len(j.entries) - 1; i >= 0 && len(lines) <= 10; i-- {
		entry := j.entries[i]
		dir := "发"
		if entry.incoming {
			dir = "收"
		}
		lines = append(lines, fmt.Sprintf("%s「%s」%s（%d 分钟前）", dir, entry.name, statusText[entry.status], max(int64(0), now.Unix()-entry.at)/60))
	}
	return strings.Join(lines, "\n")
}

type OfferInfo struct {
	Name     string
	Size     int
	Modified time.Time
}

func journalSizeText(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%d KB", n/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

// Render only the requesting peer's pre-authorized offers. The caller
// supplies times from its own clock, never a path to a shared directory.
func RecentFiles(now time.Time, offers []OfferInfo) string {
	recent := RecentOutputLines(now, offers)
	if recent == "" {
		return "工作区 out/ 里现在没有文件。智能体做出来的文件要放进 data/transfer/out/ 才能发回来"
	}
	return "工作区 out/ 里最近的文件：\n" + recent + "\n发 /取 文件名 就发给你"
}

// RecentOutputLines formats up to ten preauthorized entries for a list,
// ambiguous selector, or an answer that names too many outputs.
func RecentOutputLines(now time.Time, offers []OfferInfo) string {
	list := slices.Clone(offers)
	slices.SortStableFunc(list, func(a, b OfferInfo) int { return b.Modified.Compare(a.Modified) })
	var lines []string
	for _, f := range list {
		if f.Size < 0 || !safeOutputName(f.Name) || heldName(f.Name) {
			continue
		}
		// The original directory listing converts both timestamps to
		// floating-point wall seconds before rounding the age to minutes.
		wall := float64(now.Unix()) + float64(now.Nanosecond())/1e9
		modified := float64(f.Modified.Unix()) + float64(f.Modified.Nanosecond())/1e9
		age := max(0, int(wall-modified)/60)
		lines = append(lines, fmt.Sprintf("%d. %s（%s，%d 分钟前）", len(lines)+1, f.Name, journalSizeText(f.Size), age))
		if len(lines) == 10 {
			break
		}
	}
	return strings.Join(lines, "\n")
}
