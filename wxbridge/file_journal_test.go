package wxbridge

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestFileJournalLimitsAndLabels(t *testing.T) {
	var j FileJournal
	now := time.Unix(1800000000, 0)
	if !strings.HasPrefix(j.Text(now), "还没有") {
		t.Fatal(j.Text(now))
	}
	for i := 0; i < 32; i++ {
		if !j.Record(now.Add(time.Duration(i)*time.Minute), i%2 == 0, fmt.Sprintf("样例%d.md", i), "received") {
			t.Fatal(i)
		}
	}
	for _, name := range []string{"", "../a.txt", "a/b.txt", "私聊\n.txt", "token.txt"} {
		if j.Record(now, false, name, "held") {
			t.Fatal("unsafe name", name)
		}
	}
	if len(j.entries) != 30 || j.entries[0].name != "样例2.md" {
		t.Fatal(j.entries)
	}
	lines := strings.Split(j.Text(now.Add(33*time.Minute)), "\n")
	if len(lines) != 11 || lines[1] != "发「样例31.md」已交给智能体（2 分钟前）" || lines[10] != "收「样例22.md」已交给智能体（11 分钟前）" {
		t.Fatal(lines)
	}
	if !strings.Contains(j.Text(now), "（0 分钟前）") {
		t.Fatal("negative clock")
	}
}
func TestRecentFileOrderAndLimits(t *testing.T) {
	now := time.Unix(1800000000, 0)
	files := []OfferInfo{{"甲.txt", 1023, now.Add(-2 * time.Minute)}, {"乙.txt", 1024, now}, {"丙.txt", 1 << 20, now}, {"../bad", 0, now}}
	out := RecentFiles(now, files)
	if !strings.Contains(out, "1. 乙.txt（1 KB，0 分钟前）\n2. 丙.txt（1.0 MB，0 分钟前）\n3. 甲.txt（1023 B，2 分钟前）") || strings.Contains(out, "bad") || files[0].Name != "甲.txt" {
		t.Fatal(out)
	}
}
