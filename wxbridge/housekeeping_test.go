package wxbridge

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHousekeepingFreeMB(t *testing.T) {
	for _, q := range []struct {
		blocks, size, want int64
		ok                 bool
	}{
		{0, 4096, 0, true}, {255, 4096, 0, true}, {256, 4096, 1, true},
		{500*(1<<20) - 1, 1, 499, true}, {500, 1 << 20, 500, true},
		{1 << 62, 4096, 1 << 54, true}, {math.MaxInt64, 1 << 20, math.MaxInt64, true},
		{math.MaxInt64, 1 << 21, 0, false}, {-1, 4096, 0, false}, {3, 0, 0, false},
	} {
		if n, ok := FreeMB(q.blocks, q.size); n != q.want || ok != q.ok {
			t.Fatal(q, n, ok)
		}
	}
}

func TestHousekeepingArchives(t *testing.T) {
	now := time.Unix(5000000, 0)
	edge := now.Add(-30 * 24 * time.Hour)
	old := edge.Add(-time.Nanosecond)
	items := []ArchiveItem{
		{Folder: "outbox", Name: "earlier", Modified: old},
		{Folder: "held", Name: "expired", Modified: old},
		{Folder: "unsent", Name: "a", Kind: "file", Modified: old},
		{Folder: "unsent", Name: "b", Kind: "symlink", Modified: old},
		{Folder: "held", Name: "c", Kind: "directory", Modified: old},
		{Folder: "unknown", Name: "d", Modified: old},
		{Folder: "held", Name: "boundary", Modified: edge},
		{Folder: "held", Name: "future", Modified: now.Add(time.Hour)},
		{Folder: "held", Name: "duplicate", Modified: old},
		{Folder: "held", Name: "duplicate", Modified: now},
		{Folder: "held", Name: "a/b", Modified: old},
		{Folder: "held", Name: "gone", Kind: "missing", Modified: old},
		{Store: "second", Folder: "held", Name: "expired", Modified: old},
	}
	before := slices.Clone(items)
	if got := PruneArchives(now, items); !slices.Equal(got, []int{1, 0, 2, 12}) || !slices.Equal(items, before) {
		t.Fatal(got)
	}
}

func TestHousekeepingPerFolderAndStore(t *testing.T) {
	now := time.Unix(1700000000, 0)
	var items []ArchiveItem
	var want []int
	for _, store := range []string{"primary", "other", "group"} {
		for _, dir := range []string{"held", "outbox", "unsent"} {
			i := len(items)
			for j := 201; j >= 0; j-- {
				items = append(items, ArchiveItem{Store: store, Folder: dir, Name: fmt.Sprintf("item-%03d", j), Modified: now})
			}
			items = append(items, ArchiveItem{Store: store, Folder: dir, Name: "old", Modified: now.Add(-31 * 24 * time.Hour)})
			want = append(want, i+202, i+201, i+200)
		}
	}
	if got := PruneArchives(now, items); !slices.Equal(got, want) {
		t.Fatal(got, want)
	}
}

func TestHousekeepingCadence(t *testing.T) {
	var h Housekeeper
	t0 := time.Time{}
	wall := time.Unix(1700000000, 0)
	entries := []ArchiveItem{{Folder: "held", Name: "old", Modified: wall.Add(-31 * 24 * time.Hour)}}
	low, ok := int64(499), int64(500)
	tick := func(elapsed time.Duration, force bool, space *int64, ran, warn, tell bool) {
		t.Helper()
		out := h.CheckAt(t0.Add(elapsed), wall, force, space, []string{"甲", "乙"}, entries)
		if out.Ran != ran || out.Low != warn || (len(out.Notices) > 0) != tell || (len(out.Drop) > 0) != ran {
			t.Fatal(elapsed, out)
		}
		if tell {
			if len(out.Notices) != 2 || out.Notices[0].To != "甲" || out.Notices[1].To != "乙" ||
				out.Notices[0].Kind != "notice" || !strings.Contains(out.Notices[0].Text, "499 MB") {
				t.Fatal(out)
			}
		}
	}
	tick(0, false, &low, true, true, true)
	tick(time.Hour-time.Nanosecond, false, &low, false, false, false)
	tick(time.Hour, false, &ok, true, false, false)
	tick(2*time.Hour, false, nil, true, false, false)
	tick(3*time.Hour, false, &low, true, true, false)
	tick(12*time.Hour-time.Nanosecond, true, &low, true, true, false)
	tick(12*time.Hour, false, &low, false, false, false)
	tick(12*time.Hour, true, &low, true, true, true)
	tick(13*time.Hour, false, &low, true, true, false)
}

func TestHousekeepingNoContacts(t *testing.T) {
	now := time.Unix(100, 0)
	zero := int64(0)
	var h Housekeeper
	if r := h.Check(now, false, &zero, nil, nil); !r.Low || len(r.Notices) != 0 {
		t.Fatal(r)
	}
	if r := h.Check(now.Add(time.Hour), false, &zero, []string{"甲"}, nil); !r.Low || len(r.Notices) != 0 {
		t.Fatal(r)
	}
	if r := h.Check(now.Add(12*time.Hour), false, &zero, []string{"甲"}, nil); len(r.Notices) != 1 {
		t.Fatal(r)
	}
}

func TestHousekeepingConcurrentCalls(t *testing.T) {
	var h Housekeeper
	var wg sync.WaitGroup
	var runs, alerts atomic.Int32
	now := time.Unix(123, 0)
	mb := int64(10)
	for range 16 {
		wg.Go(func() {
			r := h.Check(now, false, &mb, []string{"甲"}, nil)
			if r.Ran {
				runs.Add(1)
			}
			alerts.Add(int32(len(r.Notices)))
		})
	}
	wg.Wait()
	if runs.Load() != 1 || alerts.Load() != 1 {
		t.Fatal(runs.Load(), alerts.Load())
	}
}
