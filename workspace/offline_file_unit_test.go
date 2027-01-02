package workspace

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

// Compare the two CLI projections without treating a missing sample as false.
func checkOfflineFileUnit(t *testing.T, root, id string, want *bool) offlineRecordView {
	t.Helper()
	record := readOfflineRecord(t, root, id)
	listed := readOfflineFilesList(t, root)
	for _, row := range listed.Workspaces {
		if row.ID != id {
			continue
		}
		expected := fileUnitMetadata{Name: id + "-files.service", Present: want}
		if !reflect.DeepEqual(row.Files.Unit, expected) {
			t.Fatalf("%s list=%+v, want %+v", id, row.Files.Unit, expected)
		}
		if want == nil {
			if record.Files != nil {
				t.Fatalf("%s: unavailable sample was reported: %+v", id, record.Files)
			}
		} else if !reflect.DeepEqual(record.Files, &offlineRecordFiles{Unit: expected, Port: 2222, SyncDir: "data"}) {
			t.Fatalf("%s status=%+v", id, record.Files)
		}
		return record
	}
	t.Fatalf("workspace %s not listed", id)
	return record
}

func TestOfflineRootFileUnitStaticObservation(t *testing.T) {
	root := newOfflineTest(t)
	rows := nativeFixture()
	rows["ws07"]["components"] = map[string]bool{"desktop": true, "rdp": true, "files": false}
	rows["ws07"]["units"] = map[string]string{"files": "ws02-files.service"}
	rows["ws02"]["units"] = map[string]string{"files": "ws07-files.service"}
	state := nativeInput(t, rows)
	offlineTestPut(t, root, testStatePath, state)
	offlineTestPut(t, root, "study/host.json", []byte("index"))
	offlineTestPut(t, root, "study/session.bin", []byte("history"))
	must(t, os.Mkdir(filepath.Join(root, offlineStateDir, offlineLock), 0700))
	before := checkOfflineFileUnit(t, root, "ws07", nil)
	// Only the derived filename matters. A non-text body and a zero-byte
	// regular file count equally. No unit text belongs in the returned JSON.
	body := bytes.Repeat([]byte{0xff, 'X', 0}, 32768)
	offlineTestPut(t, root, testUnits+"ws07-files.service", body)
	offlineTestPut(t, root, testUnits+"ws08-files.service", nil)
	offlineTestPut(t, root, testUnits+"ws02.service", []byte("other unit"))
	yes, no := true, false
	for range 2 {
		w := checkOfflineFileUnit(t, root, "ws07", &yes)
		c := checkOfflineFileUnit(t, root, "ws02", &no)
		checkOfflineFileUnit(t, root, "ws08", &yes)
		if w.Components["files"] || !c.Components["files"] || !c.Xfer.Enabled || !c.Xfer.Keyed {
			t.Fatal("component selection or transfer record inferred from unit")
		}
		raw, err := json.Marshal(w.Files)
		must(t, err)
		if string(raw) != `{"unit":{"name":"ws07-files.service","present":true},"port":2222,"syncDir":"data"}` {
			t.Fatal("unexpected file channel detail", string(raw))
		}
		if len(w.Units) != 3 || len(c.Units) != 3 || w.Units[1].Present == nil || c.Units[1].Present == nil ||
			*w.Units[1].Present || !*c.Units[1].Present {
			t.Fatal("another workspace's core unit affected this record")
		}
		if w.Desktop == nil || !w.Desktop.Installed || !w.Desktop.On || !w.Desktop.RDPOn ||
			len(w.Desktop.Units) != 3 || c.Desktop == nil || c.Desktop.Installed || len(c.Desktop.Units) != 0 {
			t.Fatal("file samples changed the recorded desktop installation")
		}
		w.Files, w.Units, w.Desktop = nil, nil, nil
		if !reflect.DeepEqual(before, w) {
			t.Fatal("record changed beyond optional unit metadata")
		}
	}
	if !bytes.Equal(offlineTestGet(t, root, testStatePath), state) ||
		!bytes.Equal(offlineTestGet(t, root, testUnits+"ws07-files.service"), body) ||
		string(offlineTestGet(t, root, "study/host.json")) != "index" ||
		string(offlineTestGet(t, root, "study/session.bin")) != "history" {
		t.Fatal("query changed an input")
	}
}

func TestOfflineRootFileUnitComponentChoice(t *testing.T) {
	root := offlineComponentsFixture(t)
	yes, no := true, false
	must(t, os.MkdirAll(filepath.Join(root, testUnits), 0700))
	if checkOfflineFileUnit(t, root, "ws07", &no).Components["files"] {
		t.Fatal("fixture should start disabled")
	}
	change := offlineTestRun(t, root, "", 0, "set-component", "ws07", "files", "on").(ComponentChange)
	if !change.Written || change.Applied || !checkOfflineFileUnit(t, root, "ws07", &no).Components["files"] {
		t.Fatal("saving a choice cannot create a unit", change)
	}
	offlineTestPut(t, root, testUnits+"ws07-files.service", []byte("sample"))
	checkOfflineFileUnit(t, root, "ws07", &yes)
	state := offlineTestGet(t, root, testStatePath)
	offlineTestRun(t, root, "", 2, "files-info", "ws07")
	offlineTestRun(t, root, "", 2, "set-component", "ws07", "files", "off")
	if !bytes.Equal(state, offlineTestGet(t, root, testStatePath)) {
		t.Fatal("unsupported operation modified state")
	}
}

func TestOfflineRootFileUnitUnavailable(t *testing.T) {
	root := newOfflineTest(t)
	yes, no := true, false
	path := filepath.Join(root, testUnits, "ws07-files.service")
	must(t, os.MkdirAll(path, 0700))
	checkOfflineFileUnit(t, root, "ws07", &no)
	must(t, os.Remove(path))
	offlineTestPut(t, root, testUnits+"ws07-files.service", []byte("sample"))
	alias := filepath.Join(root, "other")
	must(t, os.Link(path, alias))
	checkOfflineFileUnit(t, root, "ws07", nil)
	must(t, os.Remove(alias))
	checkOfflineFileUnit(t, root, "ws07", &yes)
	must(t, os.Remove(path))
	checkOfflineFileUnit(t, root, "ws07", &no)
}

func TestOfflineRootFileUnitSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercise symbolic links on Unix")
	}
	root, other := newOfflineTest(t), newOfflineTest(t)
	offlineTestPut(t, other, testUnits+"ws07-files.service", []byte("another copy"))
	must(t, os.Symlink(filepath.Join(other, "etc"), filepath.Join(root, "etc")))
	checkOfflineFileUnit(t, root, "ws07", nil)
	must(t, os.Remove(filepath.Join(root, "etc")))
	must(t, os.MkdirAll(filepath.Join(root, testUnits), 0700))
	must(t, os.Symlink(filepath.Join(other, testUnits, "ws07-files.service"), filepath.Join(root, testUnits, "ws07-files.service")))
	no := false
	checkOfflineFileUnit(t, root, "ws07", &no)
}

func TestOfflineRootFileUnitRetiredTarget(t *testing.T) {
	root := newOfflineTest(t)
	rows := retiredSummaryRows()
	offlineTestPut(t, root, testStatePath, nativeInput(t, rows))
	for _, id := range []string{"ws07", "ws08"} {
		offlineTestPut(t, root, testUnits+id+"-files.service", nil)
	}
	items := readOfflineFilesList(t, root).Workspaces
	if len(items) != 2 || items[0].ID != "ws02" || items[1].ID != "ws08" ||
		items[0].Files.Unit.Present == nil || *items[0].Files.Unit.Present ||
		items[1].Files.Unit.Present == nil || !*items[1].Files.Unit.Present {
		t.Fatal("retired file unit changed eligibility or identity", items)
	}
	offlineTestRun(t, root, "", 6, "status", "ws02")
	rows["ws02"]["xfer"] = Xfer{Enabled: true}
	offlineTestPut(t, root, testStatePath, nativeInput(t, rows))
	offlineTestRun(t, root, "", 6, "files-list")
}

func TestOfflineRootFileUnitDoesNotAuthorizeDelivery(t *testing.T) {
	root := bridgeHomeDir(t)
	m := New()
	work := create(t, m, CreateRequest{User: "sample_work"})
	comm := pair(t, m, work, "甲")
	other := create(t, m, CreateRequest{User: "unrelated"})
	for _, id := range []string{work.ID, other.ID} {
		offlineTestPut(t, root, testUnits+id+"-files.service", []byte("inert"))
	}
	check := func(enabled, grant, allowed bool) {
		t.Helper()
		raw, err := m.NativeState()
		must(t, err)
		offlineTestPut(t, root, testStatePath, raw)
		yes, no := true, false
		w := checkOfflineFileUnit(t, root, work.ID, &yes)
		c := checkOfflineFileUnit(t, root, comm.ID, &no)
		checkOfflineFileUnit(t, root, other.ID, &yes)
		if w.Components["files"] != enabled || *c.Xfer != (Xfer{Enabled: grant, Keyed: grant}) ||
			(m.AuthorizeFiles(comm.ID, work.ID) == nil) != allowed || m.AuthorizeFiles(comm.ID, other.ID) == nil {
			t.Fatal("file-unit presence changed the binding or authorization")
		}
		if !bytes.Equal(raw, offlineTestGet(t, root, testStatePath)) {
			t.Fatal("observation wrote to state")
		}
	}
	check(true, false, false)
	must(t, m.ConnectFileLink(comm.ID))
	check(true, true, true)
	must(t, m.SetContacts(comm.ID, []Contact{{Name: "乙"}}, nil))
	check(true, true, true)
	if _, err := m.Resolve(comm.ID, "甲", ""); err == nil || m.StoredPeer(comm.ID, work.ID, "甲", "") {
		t.Fatal("removed private contact retained access")
	}
	if route, err := m.Resolve(comm.ID, "乙", ""); err != nil || route.WorkID != work.ID {
		t.Fatal("new contact has no valid route", route, err)
	}
	must(t, m.SetComponent(work.ID, "files", false))
	check(false, true, false)
	must(t, m.SetFileLink(comm.ID, Xfer{}))
	must(t, m.SetComponent(work.ID, "files", true))
	check(true, false, false)
	must(t, m.Authorize(comm.ID, work.ID))
}
