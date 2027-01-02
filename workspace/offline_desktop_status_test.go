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

// Assert the serialized status surface including absence of runtime fields.
func checkOfflineDesktop(t *testing.T, root, id, expected string) offlineRecordView {
	t.Helper()
	v := readOfflineRecord(t, root, id)
	raw, err := json.Marshal(v)
	must(t, err)
	var row map[string]any
	must(t, json.Unmarshal(raw, &row))
	got, exists := row["desktop"]
	var want any
	if expected != "" {
		must(t, json.Unmarshal([]byte(expected), &want))
	}
	if exists != (expected != "") || !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: desktop = %v, want %s", id, got, expected)
	}
	return v
}

func TestOfflineRootDesktopStatusChoices(t *testing.T) {
	root := newOfflineTest(t)
	rows := nativeFixture()
	rows["ws07"]["state"] = "stopped"
	rows["ws07"]["units"] = map[string]string{"desktop": "ws02-desktop.service"}
	rows["ws02"]["setupVersion"] = 1
	offlineTestPut(t, root, testStatePath, nativeInput(t, rows))
	checkOfflineDesktop(t, root, "ws07", "")
	offlineTestPut(t, root, testUnits+"ws07-files.service", nil)
	offlineTestPut(t, root, testUnits+"ws02-desktop.service", nil)
	offlineTestPut(t, root, testUnits+"ws08-novnc.service", nil)
	checkOfflineDesktop(t, root, "ws07", "")
	checkOfflineDesktop(t, root, "ws08", "") // old row, no setup
	checkOfflineDesktop(t, root, "ws02", `{
		"installed":true,"on":true,"rdpOn":true,
		"units":[{"name":"ws02-desktop.service","present":true},
		         {"name":"ws02-xrdp.service","present":false},
		         {"name":"ws02-rdp.service","present":false}],
		"novnc":{"deployed":false}}`)
	body := bytes.Repeat([]byte{0xff, 0, 'X'}, 16384)
	offlineTestPut(t, root, testUnits+"ws07-rdp.service", body)
	offlineTestPut(t, root, testUnits+"ws07-xrdp.service", nil)
	state := offlineTestGet(t, root, testStatePath)
	const observed = `"units":[{"name":"ws07-desktop.service","present":false},
		{"name":"ws07-xrdp.service","present":true},{"name":"ws07-rdp.service","present":true}],
		"novnc":{"deployed":false}}`
	for range 2 {
		v := checkOfflineDesktop(t, root, "ws07", `{"installed":true,"on":false,"rdpOn":false,`+observed)
		if !v.Components["rdp"] || v.Components["desktop"] || v.Files == nil || !*v.Files.Unit.Present {
			t.Fatal("saved RDP choice or file unit lost")
		}
	}
	if !bytes.Equal(offlineTestGet(t, root, testStatePath), state) {
		t.Fatal("query changed saved choices")
	}
	change := offlineTestRun(t, root, "", 0, "set-component", "ws07", "desktop", "on").(ComponentChange)
	if !change.Written || change.Applied {
		t.Fatal(change)
	}
	checkOfflineDesktop(t, root, "ws07", `{"installed":true,"on":true,"rdpOn":true,`+observed)
	if !bytes.Equal(offlineTestGet(t, root, testUnits+"ws07-rdp.service"), body) {
		t.Fatal("changed unit")
	}
}

func TestOfflineRootDesktopStatusNoVNC(t *testing.T) {
	root := offlineComponentsFixture(t)
	offlineTestRun(t, root, "", 0, "set-component", "ws07", "desktop", "on")
	offlineTestPut(t, root, testUnits+"ws07-novnc.service", nil)
	must(t, os.Mkdir(filepath.Join(root, testUnits, "ws07-rdp.service"), 0700))
	must(t, os.Mkdir(filepath.Join(root, offlineStateDir, offlineLock), 0700))
	const want = `{
		"installed":true,"on":true,"rdpOn":false,
		"units":[{"name":"ws07-desktop.service","present":false},
		         {"name":"ws07-xrdp.service","present":false},
		         {"name":"ws07-rdp.service","present":false}],
		"novnc":{"deployed":true}}`
	checkOfflineDesktop(t, root, "ws07", want)
	alias := filepath.Join(root, testUnits, "ws07-desktop.service")
	must(t, os.Link(filepath.Join(root, testUnits, "ws07-novnc.service"), alias))
	checkOfflineDesktop(t, root, "ws07", "")
	must(t, os.Remove(alias))
	checkOfflineDesktop(t, root, "ws07", want)
	if runtime.GOOS != "windows" {
		other := newOfflineTest(t)
		offlineTestPut(t, other, testUnits+"ws07-desktop.service", nil)
		must(t, os.Symlink(filepath.Join(other, testUnits, "ws07-desktop.service"), alias))
		checkOfflineDesktop(t, root, "ws07", want)
	}
}

func TestOfflineRootDesktopStatusIndependentSamples(t *testing.T) {
	root := newOfflineTest(t)
	offlineTestPut(t, root, testUnits+"ws07-files.service", nil)
	offlineTestPut(t, root, testUnits+"ws07-desktop.service", nil)
	const want = `{
		"installed":true,"on":false,"rdpOn":false,
		"units":[{"name":"ws07-desktop.service","present":true},
		         {"name":"ws07-xrdp.service","present":false},
		         {"name":"ws07-rdp.service","present":false}],
		"novnc":{"deployed":false}}`
	checkOfflineDesktop(t, root, "ws07", want)
	shared := filepath.Join(root, "unrelated")
	offlineTestPut(t, root, "unrelated", []byte("unrelated"))
	for _, name := range []string{"xrdp", "novnc"} {
		path := filepath.Join(root, testUnits, "ws07-"+name+".service")
		must(t, os.Link(shared, path))
		v := checkOfflineDesktop(t, root, "ws07", "")
		if v.Files == nil || !*v.Files.Unit.Present {
			t.Fatal("ambiguous desktop sample hid file channel")
		}
		must(t, os.Remove(path))
	}
	must(t, os.Link(filepath.Join(root, testUnits, "ws07-files.service"), filepath.Join(root, "alias")))
	if checkOfflineDesktop(t, root, "ws07", want).Files != nil {
		t.Fatal("ambiguous file channel reported with desktop")
	}
	if runtime.GOOS != "windows" {
		other := newOfflineTest(t)
		must(t, os.Symlink(filepath.Join(root, "etc"), filepath.Join(other, "etc")))
		checkOfflineDesktop(t, other, "ws07", "")
	}
}
