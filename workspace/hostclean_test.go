package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

func cleanTestRecords() []Record {
	return []Record{{ID: "ws01", State: "running"}, {ID: "ws02", State: "stopped"}, {ID: "ws03", State: "destroyed"}}
}

func cleanTestApply(t *testing.T, h *HostClean, action string, input any) any {
	t.Helper()
	var raw []byte
	if input != nil {
		var err error
		raw, err = json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
	}
	r, err := h.Apply(action, raw, cleanTestRecords())
	if err != nil {
		t.Fatal(action, err)
	}
	return r
}

func cleanTestRun(t *testing.T, h *HostClean, items ...string) HostCleanRun {
	t.Helper()
	return cleanTestApply(t, h, "run", map[string][]string{"items": items}).(HostCleanRun)
}

func TestHostCleanSystem(t *testing.T) {
	var h HostClean
	first := cleanTestApply(t, &h, "scan", nil).(HostCleanScan)
	if first.Disk.FreeMB != nil || first.Disk.ThresholdMB != 4000 || first.Items == nil || first.Big == nil || first.Homes == nil || first.DataDisks == nil || h.Revision() != 0 {
		t.Fatal(first)
	}
	fixture := HostCleanInput{
		Disk: &HostCleanRoot{FreeMB: 2000, TotalMB: 16384},
		DataDisks: []HostCleanDrive{
			{Name: "sda", SizeMB: 8192, PartitionUsed: true}, {Name: "vdb", SizeMB: 4096}, {Name: "nvme1n1", SizeMB: 1024},
			{Name: "sdb", SizeMB: 1023}, {Name: "vdc", SizeMB: 8192, Mounted: true}, {Name: "xvda", SizeMB: 2048, Swap: true},
			{Name: "vdb1", SizeMB: 2048},
		},
		AptBytes: 10 * cleanMiB,
		Snaps: []HostCleanSnap{
			{Name: "app", Revision: "123", Disabled: true, Bytes: 5 * cleanMiB},
			{Name: "app", Revision: "122", Disabled: true, Bytes: 7 * cleanMiB, Stuck: true},
			{Name: "app", Revision: "124", Bytes: 23 * cleanMiB},
			{Name: "BAD", Revision: "125", Disabled: true, Bytes: 91 * cleanMiB},
		},
		JournalBytes: 256 * cleanMiB,
		Packages: []HostCleanPackage{
			{Name: "orca-ide_1.4.1_amd64.deb", Bytes: 12 * cleanMiB},
			{Name: "orca-ide_2_arm64.deb", Bytes: 40 * cleanMiB, OtherOwner: true},
			{Name: "other.deb", Bytes: 100},
		},
		Updating:   true,
		Workspaces: map[string]HostCleanWorkspace{"ws01": {Entries: []HostCleanEntry{{Kind: "npm", Bytes: 1024}}}},
	}
	s := cleanTestApply(t, &h, "scan", fixture).(HostCleanScan)
	if h.Revision() != 1 || len(s.Items) != 5 || s.Items[1].Bytes != 12*cleanMiB || s.Items[2].Bytes != 56*cleanMiB || s.Items[3].Checked || s.Items[3].Skipped == "" || len(s.DataDisks) != 2 || s.DataDisks[0].Name != "nvme1n1" {
		t.Fatal(s)
	}
	*s.Disk.FreeMB = 0
	if *cleanTestApply(t, &h, "scan", nil).(HostCleanScan).Disk.FreeMB != 2000 || h.Revision() != 1 {
		t.Fatal("snapshot alias")
	}
	r := cleanTestApply(t, &h, "auto", nil).(HostCleanRun)
	if len(r.Results) != 4 || r.Results[1].OK || r.Results[1].Bytes != 5*cleanMiB || r.Results[3].OK || *r.Before.FreeMB != 2000 || *r.After.FreeMB != 2071 || h.Revision() != 2 {
		t.Fatal(r)
	}
	s = cleanTestApply(t, &h, "scan", nil).(HostCleanScan)
	if len(s.Items) != 3 || s.Items[0].ID != "snap-old" || s.Items[0].Bytes != 7*cleanMiB || s.Items[2].ID != "ws01:caches" {
		t.Fatal(s)
	}
	cleanTestApply(t, &h, "auto", nil)
	if h.Revision() != 2 {
		t.Fatal("no-op changed revision")
	}
}

func TestHostCleanWorkspaceProtection(t *testing.T) {
	var h HostClean
	entries := []HostCleanEntry{
		{Kind: "pip", Bytes: cleanMiB}, {Kind: "go-mod", Bytes: 4 * cleanMiB, OtherOwner: true}, {Kind: "go-build", Bytes: cleanMiB, Stuck: true},
		{Kind: "old-bin", Name: "assistant.v1.old", Bytes: 2 * cleanMiB}, {Kind: "old-bin", Name: "held.old", Bytes: cleanMiB, InUse: true},
		{Kind: "old-bin", Name: "active", Bytes: cleanMiB}, {Kind: "old-bin", Name: "link.old", Bytes: cleanMiB, Irregular: true},
		{Kind: "orca", Name: "prev", AgeSeconds: 500, Bytes: 3 * cleanMiB}, {Kind: "orca", Name: "new", AgeSeconds: 200, Bytes: 9 * cleanMiB},
		{Kind: "orca", Name: "busy", AgeSeconds: 600, Bytes: 7 * cleanMiB, InUse: true},
		{Kind: "runtime", Name: "node-a", AgeSeconds: 1, Bytes: 4 * cleanMiB}, {Kind: "runtime", Name: "node-b", AgeSeconds: 1, Bytes: 9 * cleanMiB},
		{Kind: "runtime", Platform: "linux-arm64-glibc", Name: "node-c", AgeSeconds: 100, Bytes: 8 * cleanMiB},
		{Kind: "tmp", Name: "a", AgeSeconds: oldTemporaryAge, Bytes: 5 * cleanMiB},
		{Kind: "tmp", Name: "b", AgeSeconds: oldTemporaryAge - 1, Bytes: 6 * cleanMiB},
		{Kind: "tmp", Name: "c", InUse: true, AgeSeconds: oldTemporaryAge, Bytes: 10 * cleanMiB},
		{Kind: "tmp", Name: ".X11-unix", AgeSeconds: oldTemporaryAge, Bytes: 8 * cleanMiB},
	}
	ws := HostCleanWorkspace{Entries: entries, Journal: &HostCleanJournal{Bytes: 8 * cleanMiB, SidecarBytes: cleanMiB, Domain: true, Metadata: true, Copied: true, Converted: true, Changed: true}}
	q := HostCleanInput{Disk: &HostCleanRoot{100, 10000}, Workspaces: map[string]HostCleanWorkspace{"ws01": ws}}
	s := cleanTestApply(t, &h, "scan", q).(HostCleanScan)
	if len(s.Items) != 5 || s.Items[3].Checked || s.Items[3].Skipped == "" {
		t.Fatal(s.Items)
	}
	var selection []string
	for i, n := range []int64{2, 2, 7, 9, 5} {
		if s.Items[i].Bytes != n*cleanMiB {
			t.Fatal(s.Items)
		}
		selection = append(selection, s.Items[i].ID)
	}
	r := cleanTestRun(t, &h, selection...)
	if *r.After.FreeMB != 115 || r.Results[0].OK || r.Results[3].OK || r.Results[0].Bytes != cleanMiB || r.Results[3].Bytes != 0 {
		t.Fatal(r)
	}
	next := cleanTestApply(t, &h, "scan", nil).(HostCleanScan)
	if len(next.Items) != 2 || next.Items[0].Bytes != cleanMiB || next.Items[1].ID != "ws01:orca-journal" {
		t.Fatal(next)
	}
	ws.Journal.Changed = false
	cleanTestApply(t, &h, "scan", q)
	j := cleanTestRun(t, &h, "ws01:orca-journal")
	if !j.Results[0].OK || j.Results[0].Bytes != 9*cleanMiB {
		t.Fatal(j)
	}
	if cleanTestRun(t, &h, "ws01:orca-journal").Results[0].Bytes != 0 {
		t.Fatal("reclaimed a journal twice")
	}
}

func TestHostCleanBigAndRootAccounting(t *testing.T) {
	var h HostClean
	w := HostCleanWorkspace{Entries: []HostCleanEntry{
		{Kind: "directory", Parent: "src", Name: "a", Bytes: 65 * cleanMiB},
		{Kind: "directory", Parent: "src", Name: "b", Bytes: 60 * cleanMiB},
		{Kind: "directory", Parent: "src", Name: "c", Bytes: 60 * cleanMiB, Object: "same"},
		{Kind: "directory", Parent: "src", Name: "d", Bytes: 60 * cleanMiB, Object: "same"},
		{Kind: "directory", Parent: "data", Name: "disk", Bytes: 500 * cleanMiB, OffRoot: true},
		{Kind: "directory", Parent: "data", Name: "test", Bytes: 160 * cleanMiB},
		{Kind: "pip", Bytes: 200 * cleanMiB},
	}}
	other := HostCleanWorkspace{OffRoot: true, Entries: []HostCleanEntry{{Kind: "npm", Bytes: 100 * cleanMiB}}}
	q := HostCleanInput{Disk: &HostCleanRoot{100, 15000}, Workspaces: map[string]HostCleanWorkspace{"ws01": w, "ws02": other}}
	s := cleanTestApply(t, &h, "scan", q).(HostCleanScan)
	if len(s.Homes) != 1 || s.Homes[0].Bytes != 545*cleanMiB || len(s.Big) != 2 || s.Big[0].Path != "src" || s.Big[1].Path != "data/test" {
		t.Fatal(s)
	}
	result := cleanTestRun(t, &h, "ws02:caches")
	if *result.After.FreeMB != 100 || result.Results[0].Bytes != 100*cleanMiB {
		t.Fatal(result)
	}
	w.Partial = true
	q.Workspaces["ws01"] = w
	s = cleanTestApply(t, &h, "scan", q).(HostCleanScan)
	if !s.Partial || len(s.Homes) > 0 || len(s.Big) > 0 || len(s.Items) != 1 {
		t.Fatal(s)
	}
}

func TestHostCleanRejectAndBusy(t *testing.T) {
	var h HostClean
	first := cleanTestApply(t, &h, "scan", HostCleanInput{Busy: true, AptBytes: 10})
	for _, tc := range []struct {
		action, raw string
		code        int
	}{
		{"run", `{"items":[]}`, 2}, {"run", `{"items":["apt-cache","apt-cache"]}`, 2},
		{"run", `{"items":["apt-cache","ws03:caches"]}`, 2}, {"run", `{"items":["ws01:directory"]}`, 2},
		{"run", `{"items":["apt-cache"],"extra":1}`, 2}, {"run", `{"items":["apt-cache"]}`, 5},
		{"scan", `{"aptBytes":-1}`, 2}, {"scan", `{"disk":{"freeMB":2,"totalMB":1}}`, 2},
		{"scan", `{"workspaces":{"ws01":{"entries":[{"name":"../tmp","kind":"tmp"}]}}}`, 2},
		{"scan", `{"workspaces":{"ws03":{}}}`, 2}, {"scan", `{"path":"relative"}`, 2},
		{"auto", `{"items":[]}`, 2}, {"other", `{}`, 2},
	} {
		_, err := h.Apply(tc.action, []byte(tc.raw), cleanTestRecords())
		var e *SetupError
		if !errors.As(err, &e) || e.Code != tc.code {
			t.Fatal(tc, err)
		}
	}
	auto := cleanTestApply(t, &h, "auto", nil).(HostCleanRun)
	now, err := h.Apply("scan", []byte("{ }"), cleanTestRecords())
	if err != nil || auto.Skipped == "" || len(auto.Results) != 0 || h.Revision() != 1 || !reflect.DeepEqual(first, now) {
		t.Fatal(auto, err, h.Revision())
	}
	raw := fmt.Sprintf("%-4096s", `{"items":["journal"]}`)
	if got, e := ParseHostCleanItems([]byte(raw), nil); e != nil || !slices.Equal(got, []string{"journal"}) {
		t.Fatal(got, e)
	}
	if _, e := ParseHostCleanItems([]byte(raw+" "), nil); e == nil {
		t.Fatal("oversized request")
	}
	if _, e := ParseHostCleanItems([]byte(`{"items":[`+strings.Repeat(`"journal",`, 64)+`"journal"]}`), nil); e == nil {
		t.Fatal("too many")
	}
}

func TestHostCleanFractionalAndConcurrent(t *testing.T) {
	var h HostClean
	cleanTestApply(t, &h, "scan", HostCleanInput{Disk: &HostCleanRoot{1, 10}, AptBytes: cleanMiB / 2, JournalBytes: journalKeep + cleanMiB/2})
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := h.Apply("run", []byte(`{"items":["apt-cache","journal"]}`), nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	s := cleanTestApply(t, &h, "scan", nil).(HostCleanScan)
	if *s.Disk.FreeMB != 2 || len(s.Items) != 0 || h.Revision() != 2 {
		t.Fatal(s, h.Revision())
	}
}
