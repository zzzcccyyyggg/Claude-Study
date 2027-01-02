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

// Check the wire keys, including absent versus explicitly false and the
// absence of live service observations. A nil flag means name only.
func checkCoreUnits(t *testing.T, root, id string, flags ...any) offlineRecordView {
	t.Helper()
	view := readOfflineRecord(t, root, id)
	body, err := json.Marshal(view)
	must(t, err)
	var obj map[string]json.RawMessage
	must(t, json.Unmarshal(body, &obj))
	raw, ok := obj["units"]
	if len(flags) == 0 {
		if ok {
			t.Fatalf("unexpected unit observation %s", raw)
		}
		return view
	}
	var got []map[string]any
	must(t, json.Unmarshal(raw, &got))
	var want []map[string]any
	for i, suffix := range []string{"-net.service", ".service", "-proxy.service"} {
		row := map[string]any{"name": id + suffix}
		if flags[i] != nil {
			row["present"] = flags[i]
		}
		want = append(want, row)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s units=%s, want %v", id, raw, want)
	}
	for _, field := range []string{"derivedState", "listen", "firewall", "user", "contacts"} {
		if obj[field] != nil {
			t.Fatalf("unexpected status field %s", field)
		}
	}
	return view
}

func TestOfflineRootRecordStatusCoreUnits(t *testing.T) {
	root := newOfflineTest(t)
	rows := nativeFixture()
	rows["ws07"]["units"] = []string{"ws02.service", "sample7.service", "../untrusted"}
	rows["ws07"]["state"], rows["ws07"]["failedStep"] = "failed", "工作区服务"
	rows["ws08"]["state"], rows["ws08"]["homeKept"] = "destroyed", true
	state := nativeInput(t, rows)
	offlineTestPut(t, root, testStatePath, state)
	offlineTestPut(t, root, "study/host.json", []byte("index"))
	offlineTestPut(t, root, "study/session.bin", []byte("history"))
	must(t, os.Mkdir(filepath.Join(root, offlineStateDir, offlineLock), 0700))
	checkCoreUnits(t, root, "ws07")
	must(t, os.MkdirAll(filepath.Join(root, testUnits), 0700))
	checkCoreUnits(t, root, "ws07", false, false, false)
	body := bytes.Repeat([]byte{0xff, 0, 'Z'}, 1<<16)
	offlineTestPut(t, root, testUnits+"ws07-net.service", body)
	offlineTestPut(t, root, testUnits+"ws07-proxy.service", nil)
	for _, name := range []string{"ws07.slice", "ws07-files.service", "ws07-desktop.service", "sample7.service", "ws02.service", "ws08.service"} {
		offlineTestPut(t, root, testUnits+name, []byte("inert"))
	}
	w := checkCoreUnits(t, root, "ws07", true, false, true)
	c := checkCoreUnits(t, root, "ws02", false, true, false)
	r := checkCoreUnits(t, root, "ws08", false, true, false)
	if w.State != "failed" || w.FailedStep == nil || *w.FailedStep != "工作区服务" || w.Desktop == nil || w.Files == nil ||
		c.State != "running" || c.Xfer == nil || !c.Xfer.Enabled || r.State != "destroyed" {
		t.Fatal("unit observations changed the saved role, state or optional samples")
	}
	offlineTestPut(t, root, testUnits+"ws07.service", nil)
	checkCoreUnits(t, root, "ws07", true, true, true)
	must(t, os.Remove(filepath.Join(root, testUnits, "ws07-net.service")))
	checkCoreUnits(t, root, "ws07", false, true, true)
	if !bytes.Equal(state, offlineTestGet(t, root, testStatePath)) ||
		string(offlineTestGet(t, root, "study/host.json")) != "index" ||
		string(offlineTestGet(t, root, "study/session.bin")) != "history" {
		t.Fatal("query wrote to the indexed copy")
	}
}

func TestOfflineRootRecordStatusCoreUnitsUnavailable(t *testing.T) {
	root := newOfflineTest(t)
	path := filepath.Join(root, testUnits, "ws07.service")
	must(t, os.MkdirAll(path, 0700))
	offlineTestPut(t, root, testUnits+"ws07-proxy.service", nil)
	checkCoreUnits(t, root, "ws07", false, false, true)
	must(t, os.Remove(path))
	offlineTestPut(t, root, testUnits+"ws07.service", nil)
	alias := filepath.Join(root, "additional-link")
	must(t, os.Link(path, alias))
	checkCoreUnits(t, root, "ws07", false, nil, true)
	must(t, os.Remove(alias))
	checkCoreUnits(t, root, "ws07", false, true, true)
}

func TestOfflineRootRecordStatusCoreUnitsSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercise symbolic links on Unix")
	}
	root, other := newOfflineTest(t), newOfflineTest(t)
	offlineTestPut(t, other, testUnits+"ws07.service", []byte("unrelated"))
	must(t, os.Symlink(filepath.Join(other, "etc"), filepath.Join(root, "etc")))
	checkCoreUnits(t, root, "ws07")
	must(t, os.Remove(filepath.Join(root, "etc")))
	offlineTestPut(t, root, testUnits+"ws07-net.service", nil)
	must(t, os.Symlink(filepath.Join(other, testUnits, "ws07.service"), filepath.Join(root, testUnits, "ws07.service")))
	checkCoreUnits(t, root, "ws07", true, false, false)
	if string(offlineTestGet(t, other, testUnits+"ws07.service")) != "unrelated" {
		t.Fatal("modified unrelated copy")
	}
}
