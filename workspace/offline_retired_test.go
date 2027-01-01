package workspace

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func retiredSummaryRows() map[string]map[string]any {
	rows := nativeFixture()
	former := rows["ws07"]
	former["state"], former["homeKept"], former["port"] = "destroyed", true, 6768
	delete(former, "id")
	comm := rows["ws02"]
	comm["state"], comm["link"], comm["xfer"] = "stopped", Link{}, Xfer{}
	rows["ws08"]["state"], rows["ws08"]["memoryMB"] = "running", 5120
	return rows
}

func TestOfflineRootRetiredSummaryClosed(t *testing.T) {
	root := newOfflineTest(t)
	rows := retiredSummaryRows()
	// An unrelated, valid route must neither disappear nor be rebound.
	other := nativeFixture()["ws02"]
	other["target"], other["port"] = "ws08", 7770
	rows["ws03"] = other
	raw := nativeInput(t, rows)
	offlineTestPut(t, root, testStatePath, raw)
	offlineTestPut(t, root, testLimits, []byte("RESERVED_PORTS=7773,7772\nCOMM=private\nCOMPUTE=task\n"))
	offlineTestPut(t, root, "proc/meminfo", []byte("MemTotal: 8388608 kB\n"))
	items := readOfflineFilesList(t, root).Workspaces
	if len(items) != 3 || items[0].ID != "ws02" || items[0].State != "stopped" || items[0].Files.User != "ws02f" ||
		items[1].ID != "ws03" || items[2].ID != "ws08" || items[2].Files.Address != "10.200.7.2" {
		t.Fatal("lost an unrelated workspace or listed the retired target", items)
	}
	view := readOfflineHost(t, root)
	c := view.Capacity
	if c.MemCommittedMB == nil || *c.MemCommittedMB != 5120 || c.MemAllocatableMB == nil ||
		*c.MemAllocatableMB != 7424 || !reflect.DeepEqual(c.ReservedPorts, []int{7772, 7773}) ||
		!view.Features.Private || !view.Features.Compute.Enabled {
		t.Fatal(view)
	}
	if !bytes.Equal(offlineTestGet(t, root, testStatePath), raw) {
		t.Fatal("retired source changed")
	}
	// Reading the reports does not make the source importable or writable.
	for _, load := range []func([]byte) (*Manager, error){LoadNativeState, LoadNativeStateV38} {
		if m, err := load(raw); m != nil || err != ErrInvalid {
			t.Fatal("restored an invalid binding", m, err)
		}
	}
	unbound, _, err := decodeNativeUnits(raw, false)
	must(t, err)
	if data, err := unbound.NativeState(); data != nil || err != ErrState {
		t.Fatal("serialized a detached target", data, err)
	}
}

func TestOfflineRootRetiredSummaryRequiresClosedEvidence(t *testing.T) {
	root := newOfflineTest(t)
	for _, name := range []string{
		"missing-target", "destroying", "missing-retention", "not-retained", "wrong-role",
		"legacy-link", "null-link", "legacy-xfer", "null-xfer", "incomplete-link", "incomplete-xfer",
		"enabled-link", "paired", "enabled-xfer", "keyed", "another-open", "another-unknown", "duplicate-port", "duplicate-user",
	} {
		t.Run(name, func(t *testing.T) {
			rows := retiredSummaryRows()
			target, comm := rows["ws07"], rows["ws02"]
			switch name {
			case "missing-target":
				delete(rows, "ws07")
			case "destroying":
				target["state"] = "destroying"
			case "missing-retention":
				delete(target, "homeKept")
			case "not-retained":
				target["homeKept"] = false
			case "wrong-role":
				other := nativeFixture()["ws02"]
				other["target"], other["port"] = "ws08", 7770
				rows["ws03"], comm["target"] = other, "ws03"
			case "legacy-link":
				delete(comm, "link")
			case "null-link":
				comm["link"] = nil
			case "legacy-xfer":
				delete(comm, "xfer")
			case "null-xfer":
				comm["xfer"] = nil
			case "incomplete-link":
				comm["link"] = map[string]bool{"enabled": false}
			case "incomplete-xfer":
				comm["xfer"] = map[string]bool{"enabled": false}
			case "enabled-link":
				comm["link"] = Link{Enabled: true}
			case "paired":
				comm["link"] = Link{Enabled: true, Paired: true}
			case "enabled-xfer":
				comm["xfer"] = Xfer{Enabled: true}
			case "keyed":
				comm["xfer"] = Xfer{Enabled: true, Keyed: true}
			case "another-open":
				other := nativeFixture()["ws02"]
				other["port"] = 7770
				rows["ws03"] = other
			case "another-unknown":
				other := retiredSummaryRows()["ws02"]
				other["target"], other["port"] = "ws04", 7770
				rows["ws03"] = other
			case "duplicate-port":
				rows["ws08"]["port"] = comm["port"]
			case "duplicate-user":
				rows["ws08"]["user"] = target["user"]
			}
			offlineTestPut(t, root, testStatePath, nativeInput(t, rows))
			for _, action := range []string{"files-list", "host-status"} {
				offlineTestRun(t, root, "", 6, action)
			}
		})
	}
}

func TestOfflineRootRetiredSummaryNoOtherEntry(t *testing.T) {
	root := newOfflineTest(t)
	raw := nativeInput(t, retiredSummaryRows())
	offlineTestPut(t, root, testStatePath, raw)
	for _, args := range [][]string{
		{"status", "ws08"}, {"wxbridge-status", "ws02"}, {"compute", "status", "ws08"},
		{"fw-compat"}, {"wxbridge-mode", "ws02", "manual"}, {"set-component", "ws02", "files", "on"},
		{"compute", "set", "ws08"}, {"set-contacts", "ws02"},
	} {
		offlineTestRun(t, root, "{}", 6, args...)
	}
	for _, marker := range []string{"study/host.json", "study/session.bin"} {
		offlineTestPut(t, root, marker, []byte("marker"))
		for _, action := range []string{"files-list", "host-status"} {
			offlineTestRun(t, root, "", 6, action)
		}
		if string(offlineTestGet(t, root, marker)) != "marker" {
			t.Fatal("indexed or historical input changed")
		}
		must(t, os.Remove(filepath.Join(root, marker)))
	}
	readOfflineHost(t, root)
	readOfflineFilesList(t, root)
	if !bytes.Equal(offlineTestGet(t, root, testStatePath), raw) {
		t.Fatal("a rejected command changed the state")
	}
}

func TestOfflineRootRetiredSummaryLinkedMarkers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("portable symlink case runs on Unix")
	}
	other := bridgeHomeDir(t)
	for _, marker := range []string{"study", "study/host.json", "study/session.bin"} {
		root := newOfflineTest(t)
		raw := nativeInput(t, retiredSummaryRows())
		offlineTestPut(t, root, testStatePath, raw)
		target := other
		if marker != "study" {
			must(t, os.Mkdir(filepath.Join(root, "study"), 0700))
			target = filepath.Join(other, "absent")
		}
		path := filepath.Join(root, marker)
		must(t, os.Symlink(target, path))
		for _, action := range []string{"files-list", "host-status"} {
			offlineTestRun(t, root, "", 6, action)
		}
		if link, err := os.Readlink(path); err != nil || link != target ||
			!bytes.Equal(offlineTestGet(t, root, testStatePath), raw) {
			t.Fatal("changed a marker or source record", marker)
		}
	}
}
