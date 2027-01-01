package workspace

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
)

func offlineComponentsFixture(t *testing.T) string {
	t.Helper()
	rows := nativeFixture()
	rows["ws07"]["state"] = "stopped"
	rows["ws02"]["state"], rows["ws02"]["failedStep"], rows["ws02"]["setupVersion"] = "failed", "环境安装", 1
	for _, id := range []string{"ws02", "ws07", "ws08"} {
		rows[id]["components"] = map[string]bool{"desktop": false, "rdp": false, "files": false, "wxbridge": false}
	}
	root := bridgeHomeDir(t)
	// Start with canonical state to distinguish edits from v1 normalization.
	raw, err := restoredNative(t, rows).NativeState()
	must(t, err)
	offlineTestPut(t, root, testStatePath, append(raw, '\n'))
	return root
}

func TestOfflineRootComponentSelection(t *testing.T) {
	root := offlineComponentsFixture(t)
	// No host configuration, control directory or unit file is required.
	var want map[string]any
	must(t, json.Unmarshal(offlineTestGet(t, root, testStatePath), &want))
	for _, id := range []string{"ws07", "ws02", "ws08"} {
		names := []string{"desktop", "rdp", "files", "files"}
		if id == "ws08" {
			names = []string{"files"} // no desktop installation
		}
		for _, name := range names {
			before := readOfflineRecord(t, root, id)
			got := offlineTestRun(t, root, "", 0, "set-component", id, name, "on").(ComponentChange)
			if !got.Written || !got.On || got.Applied || got.ID != id || got.Component != name ||
				!slices.Equal(got.Trace, []string{"save"}) {
				t.Fatal(got)
			}
			before.Components[name] = true
			if !reflect.DeepEqual(before, readOfflineRecord(t, root, id)) {
				t.Fatal("unexpected status change", id, name)
			}
			row := want["workspaces"].(map[string]any)[id].(map[string]any)
			row["updatedAt"] = "2023-11-14T22:13:20Z"
			row["components"].(map[string]any)[name] = true
			var saved map[string]any
			must(t, json.Unmarshal(offlineTestGet(t, root, testStatePath), &saved))
			if !reflect.DeepEqual(want, saved) {
				t.Fatal("modified unrelated state", id, name)
			}
		}
	}
	for _, path := range []string{"etc", "run", "home", "study", offlineStateDir + "/" + offlineLock} {
		if _, err := os.Lstat(filepath.Join(root, path)); !os.IsNotExist(err) {
			t.Fatal("unexpected output", path, err)
		}
	}
}

func TestOfflineRootComponentPreconditions(t *testing.T) {
	root := offlineComponentsFixture(t)
	before := offlineTestGet(t, root, testStatePath)
	offlineTestRun(t, root, "", 7, "set-component", "ws01", "files", "on")
	offlineTestRun(t, root, "", 3, "set-component", "ws07", "rdp", "on")
	for _, name := range []string{"desktop", "rdp"} {
		offlineTestRun(t, root, "", 3, "set-component", "ws08", name, "on")
	}
	for _, name := range []string{"desktop", "rdp", "files"} {
		offlineTestRun(t, root, "", 2, "set-component", "ws07", name, "off")
	}
	if !bytes.Equal(before, offlineTestGet(t, root, testStatePath)) {
		t.Fatal("invalid operation wrote inventory")
	}
	for _, state := range []string{"running", "starting", "stopping", "allocating", "provisioning", "destroying", "destroyed"} {
		rows := nativeFixture()
		rows["ws08"]["state"], rows["ws08"]["setupVersion"] = state, 1
		data := nativeInput(t, rows)
		offlineTestPut(t, root, testStatePath, data)
		for _, name := range []string{"desktop", "rdp", "files"} {
			offlineTestRun(t, root, "", 3, "set-component", "ws08", name, "on")
		}
		if !bytes.Equal(data, offlineTestGet(t, root, testStatePath)) {
			t.Fatal("unsupported state was changed", state)
		}
	}
}

func TestOfflineRootComponentWriteGuards(t *testing.T) {
	args := []string{"set-component", "ws07", "desktop", "on"}
	for _, marker := range []string{"study/session.bin", "study/host.json", offlineStateDir + "/" + offlineLock} {
		root := offlineComponentsFixture(t)
		before := offlineTestGet(t, root, testStatePath)
		code := 3
		if marker == offlineStateDir+"/"+offlineLock {
			code = 5
			must(t, os.Mkdir(filepath.Join(root, marker), 0700))
		} else {
			offlineTestPut(t, root, marker, []byte("backup"))
		}
		offlineTestRun(t, root, "", code, args...)
		if !bytes.Equal(before, offlineTestGet(t, root, testStatePath)) {
			t.Fatal("changed protected copy", marker)
		}
	}
	t.Run("hard-link", func(t *testing.T) {
		root := offlineComponentsFixture(t)
		before := offlineTestGet(t, root, testStatePath)
		other := filepath.Join(t.TempDir(), "other")
		if err := os.Link(filepath.Join(root, testStatePath), other); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		offlineTestRun(t, root, "", 6, args...)
		if !bytes.Equal(before, offlineTestGet(t, root, testStatePath)) {
			t.Fatal("replaced linked inventory")
		}
		must(t, os.Remove(other))
		offlineTestRun(t, root, "", 0, args...)
	})
	t.Run("symlink", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlink test runs on Unix")
		}
		root, other := offlineComponentsFixture(t), offlineComponentsFixture(t)
		before := offlineTestGet(t, other, testStatePath)
		path := filepath.Join(root, testStatePath)
		must(t, os.Remove(path))
		must(t, os.Symlink(filepath.Join(other, testStatePath), path))
		offlineTestRun(t, root, "", 6, args...)
		if _, err := os.Readlink(path); err != nil || !bytes.Equal(before, offlineTestGet(t, other, testStatePath)) {
			t.Fatal("modified linked inventory", err)
		}
	})
}
