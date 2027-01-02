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

const beforeDesktopSetup = `{"installed":false,"on":false,"rdpOn":false,"units":[],"novnc":{"deployed":false}}`

const noDesktopFiles = `"units":[{"name":"ws07-desktop.service","present":false},
	{"name":"ws07-xrdp.service","present":false},{"name":"ws07-rdp.service","present":false}],
	"novnc":{"deployed":false}}`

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
	checkOfflineDesktop(t, root, "ws07", `{"installed":true,"on":false,"rdpOn":false,`+noDesktopFiles)
	checkOfflineDesktop(t, root, "ws08", beforeDesktopSetup)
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

func TestOfflineRootDesktopStatusNegativeSamples(t *testing.T) {
	root := newOfflineTest(t)
	// Saving a setup choice cannot manufacture a trusted sample directory.
	checkOfflineDesktop(t, root, "ws07", "")
	checkOfflineDesktop(t, root, "ws02", "")
	dir := filepath.Join(root, testUnits)
	offlineTestPut(t, root, "etc/systemd/system", []byte("not a directory"))
	checkOfflineDesktop(t, root, "ws07", "")
	must(t, os.Remove(dir))
	must(t, os.Mkdir(dir, 0700))
	offlineTestPut(t, root, "study/host.json", []byte("index"))
	offlineTestPut(t, root, "study/session.bin", []byte("history"))
	must(t, os.Mkdir(filepath.Join(root, offlineStateDir, offlineLock), 0700))
	state := offlineTestGet(t, root, testStatePath)
	const disabled = `{"installed":true,"on":false,"rdpOn":false,` + noDesktopFiles
	for range 2 {
		v := checkOfflineDesktop(t, root, "ws07", disabled)
		if v.State != "running" || !v.Components["rdp"] || v.SetupVersion != 2 ||
			len(v.Units) != 3 || v.Files == nil || v.Files.Unit.Present == nil || *v.Files.Unit.Present {
			t.Fatal("empty sample changed a stored choice or hid another observation")
		}
		checkOfflineDesktop(t, root, "ws02", beforeDesktopSetup)
	}
	names, err := os.ReadDir(dir)
	must(t, err)
	if len(names) != 0 || !bytes.Equal(state, offlineTestGet(t, root, testStatePath)) ||
		string(offlineTestGet(t, root, "study/host.json")) != "index" ||
		string(offlineTestGet(t, root, "study/session.bin")) != "history" {
		t.Fatal("read-only query changed indexed fixture")
	}
	// No positive observations remain after any shared name is removed.
	offlineTestPut(t, root, "unrelated", []byte("sample"))
	for _, part := range []string{"desktop", "xrdp", "rdp", "novnc"} {
		path := filepath.Join(dir, "ws07-"+part+".service")
		must(t, os.Link(filepath.Join(root, "unrelated"), path))
		if checkOfflineDesktop(t, root, "ws07", "").Files == nil {
			t.Fatal("ambiguous desktop sample hid file channel")
		}
		must(t, os.Remove(path))
		checkOfflineDesktop(t, root, "ws07", disabled)
	}
}

func TestOfflineRootDesktopStatusBeforeSetup(t *testing.T) {
	root := newOfflineTest(t)
	rows := nativeFixture()
	rows["ws08"]["setupVersion"] = 0
	rows["ws07"]["state"] = "failed"
	rows["ws07"]["failedStep"] = "环境安装"
	delete(rows["ws07"], "components")
	offlineTestPut(t, root, testStatePath, nativeInput(t, rows))
	offlineTestPut(t, root, testUnits+"ws08-desktop.service", []byte("left over"))
	// An unreadable sample would suppress the projection after setup.
	// Before setup it is never needed, even for a legacy communication row.
	alias := filepath.Join(root, testUnits, "ws02-novnc.service")
	must(t, os.Link(filepath.Join(root, testUnits, "ws08-desktop.service"), alias))
	for _, id := range []string{"ws02", "ws08"} {
		v := checkOfflineDesktop(t, root, id, beforeDesktopSetup)
		if v.SetupVersion != 0 || !v.Components["desktop"] || !v.Components["rdp"] {
			t.Fatal("default choices lost before setup", id)
		}
	}
	v := checkOfflineDesktop(t, root, "ws07", `{"installed":true,"on":true,"rdpOn":true,`+noDesktopFiles)
	if v.State != "failed" || v.FailedStep == nil || *v.FailedStep != "环境安装" {
		t.Fatal("desktop status masked saved failure")
	}
	rows["ws02"]["setupVersion"] = 1
	offlineTestPut(t, root, testStatePath, nativeInput(t, rows))
	checkOfflineDesktop(t, root, "ws02", "")
	must(t, os.Remove(alias))
	checkOfflineDesktop(t, root, "ws02", `{
		"installed":true,"on":true,"rdpOn":true,
		"units":[{"name":"ws02-desktop.service","present":false},
		         {"name":"ws02-xrdp.service","present":false},
		         {"name":"ws02-rdp.service","present":false}],
		"novnc":{"deployed":false}}`)
}

func TestOfflineRootDesktopStatusNegativeSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercise symbolic links on Unix")
	}
	root, other := newOfflineTest(t), newOfflineTest(t)
	offlineTestPut(t, other, testUnits+"ws07-desktop.service", []byte("other"))
	linked := filepath.Join(root, "etc")
	must(t, os.Symlink(filepath.Join(other, "etc"), linked))
	checkOfflineDesktop(t, root, "ws07", "")
	checkOfflineDesktop(t, root, "ws02", "")
	must(t, os.Remove(linked))
	dir := filepath.Join(root, testUnits)
	must(t, os.MkdirAll(dir, 0700))
	for _, part := range []string{"desktop", "xrdp", "rdp", "novnc"} {
		must(t, os.Symlink(filepath.Join(other, testUnits, "ws07-desktop.service"),
			filepath.Join(dir, "ws07-"+part+".service")))
	}
	checkOfflineDesktop(t, root, "ws07", `{"installed":true,"on":false,"rdpOn":false,`+noDesktopFiles)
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
