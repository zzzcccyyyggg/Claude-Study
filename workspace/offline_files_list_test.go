package workspace

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func readOfflineFilesList(t *testing.T, root string) offlineFilesView {
	t.Helper()
	result, err := runOfflineRoot(root, []string{"files-list"}, unexpectedStatusInput{t}, func() time.Time {
		t.Fatal("files-list queried the host clock")
		return time.Time{}
	})
	must(t, err)
	return result.(offlineFilesView)
}

func TestOfflineRootFilesListStaticOnly(t *testing.T) {
	root := newOfflineTest(t)
	before := offlineTestGet(t, root, testStatePath)
	offlineTestPut(t, root, testLimits, []byte{0xff})
	offlineTestPut(t, root, "study/host.json", []byte("index"))
	offlineTestPut(t, root, "study/session.bin", []byte("history"))
	must(t, os.Mkdir(filepath.Join(root, offlineStateDir, offlineLock), 0700))
	view := readOfflineFilesList(t, root)
	// The record contains bogus home, CIDR and ID fields, a paired communication
	// zone and a running workspace. None can supply a live observation.
	raw, err := json.Marshal(view)
	must(t, err)
	var got, want any
	must(t, json.Unmarshal(raw, &got))
	must(t, json.Unmarshal([]byte(`{"scope":"offline-record-only","workspaces":[
		{"id":"ws02","state":"running","user":"comm_user","files":{
			"unit":{"name":"ws02-files.service"},"address":"10.200.1.2","port":2222,
			"user":"ws02f","workspaceUser":"comm_user","syncDir":"data"}},
		{"id":"ws07","state":"running","user":"sample7","files":{
			"unit":{"name":"ws07-files.service"},"address":"10.200.6.2","port":2222,
			"user":"ws07f","workspaceUser":"sample7","syncDir":"data"}},
		{"id":"ws08","state":"stopped","user":"ws08","files":{
			"unit":{"name":"ws08-files.service"},"address":"10.200.7.2","port":2222,
			"user":"ws08f","workspaceUser":"ws08","syncDir":"data"}}
	]}`), &want))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected file list: %s", raw)
	}
	if !bytes.Equal(before, offlineTestGet(t, root, testStatePath)) ||
		string(offlineTestGet(t, root, "study/host.json")) != "index" ||
		string(offlineTestGet(t, root, "study/session.bin")) != "history" {
		t.Fatal("modified source files")
	}
	if _, err := os.Lstat(filepath.Join(root, offlineStateDir, offlineLock)); err != nil {
		t.Fatal("removed another operation's lock", err)
	}
}

func TestOfflineRootFilesListMembership(t *testing.T) {
	root := newOfflineTest(t)
	rows := nativeFixture()
	rows["ws07"]["components"] = map[string]bool{"desktop": false, "rdp": true, "files": false}
	for _, state := range []string{"allocating", "provisioning", "stopped", "failed", "destroying", "destroyed"} {
		rows["ws08"]["state"] = state
		offlineTestPut(t, root, testStatePath, nativeInput(t, rows))
		out := readOfflineFilesList(t, root).Workspaces
		if len(out) < 2 || out[0].ID != "ws02" || out[1].ID != "ws07" {
			t.Fatal(state, out)
		}
		if state == "destroying" || state == "destroyed" {
			if len(out) != 2 {
				t.Fatal(state, out)
			}
		} else if len(out) != 3 || out[2].ID != "ws08" || out[2].State != state {
			t.Fatal(state, out)
		}
	}
	offlineTestPut(t, root, testStatePath, nativeInput(t, map[string]map[string]any{}))
	if out := readOfflineFilesList(t, root).Workspaces; out == nil || len(out) != 0 {
		t.Fatal("empty inventory must be an empty array", out)
	}
}

func TestOfflineRootFilesListRejectsAndRecovers(t *testing.T) {
	root := newOfflineTest(t)
	before := offlineTestGet(t, root, testStatePath)
	offlineTestRun(t, root, "", 2, "files-list", "ws02")
	offlineTestRun(t, root, "", 2, "files-info", "ws02")
	rows := nativeFixture()
	rows["ws08"]["user"] = "sample7"
	for _, bad := range [][]byte{[]byte(`{"version":1`), nativeInput(t, rows), append(before, bytes.Repeat([]byte(" "), 512<<10)...)} {
		offlineTestPut(t, root, testStatePath, bad)
		offlineTestRun(t, root, "", 6, "files-list")
		if !bytes.Equal(bad, offlineTestGet(t, root, testStatePath)) {
			t.Fatal("modified rejected state")
		}
	}
	offlineTestPut(t, root, testStatePath, before)
	if len(readOfflineFilesList(t, root).Workspaces) != 3 {
		t.Fatal("could not recover after state repair")
	}
}

func TestOfflineRootFilesListRejectsLinks(t *testing.T) {
	t.Run("hard-link", func(t *testing.T) {
		root := newOfflineTest(t)
		other := filepath.Join(t.TempDir(), "second-name")
		if err := os.Link(filepath.Join(root, testStatePath), other); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		offlineTestRun(t, root, "", 6, "files-list")
		must(t, os.Remove(other))
		readOfflineFilesList(t, root)
	})
	t.Run("linked-state", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("portable symlink case runs on Unix")
		}
		root, other := newOfflineTest(t), newOfflineTest(t)
		name := filepath.Join(root, testStatePath)
		must(t, os.Remove(name))
		must(t, os.Symlink(filepath.Join(other, testStatePath), name))
		offlineTestRun(t, root, "", 6, "files-list")
	})
}
