package workspace

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func checkOfflineRefresh(t *testing.T, root string, changed int, failed ...string) {
	t.Helper()
	got := offlineTestRun(t, root, "", 0, "fw-compat").(offlineRefreshResult)
	if got.Scope != "offline-contact-files-only" || got.CommControl != changed || !slices.Equal(got.Failed, failed) {
		t.Fatalf("unexpected refresh result %+v, want %d updates and failures %v", got, changed, failed)
	}
}

func TestOfflineRootRefreshZonesAndRetry(t *testing.T) {
	root := bridgeHomeDir(t)
	rows := nativeFixture()
	for id, state := range map[string]string{"ws01": "stopped", "ws03": "destroying", "ws04": "destroyed", "ws05": "running"} {
		rows[id] = map[string]any{
			"role": Comm, "state": state, "port": 7767 + int(id[3]-'0'), "target": "ws07",
			"contact": "旧格式", "createdAt": nativeEpoch, "updatedAt": nativeEpoch,
		}
	}
	state := nativeInput(t, rows)
	const leaf = "/contacts.json"
	untouched := map[string][]byte{
		testStatePath:                   state,
		testLimits:                      []byte("COMM=private\n"),
		testCommPath + "mode.json":      []byte("{\"mode\":\"manual\",\"seq\":7}\n"),
		testCommPath + "off":            {},
		testCommPath + "target-home":    []byte("/home/sample7\n"),
		testCommPath + "unrelated":      []byte("keep"),
		commRoleControl + "ws03/other":  []byte("untouched"),
		commRoleControl + "ws04" + leaf: []byte("destroyed"),
		commRoleControl + "ws07" + leaf: []byte("work"),
	}
	for name, data := range untouched {
		offlineTestPut(t, root, name, data)
	}
	offlineTestPut(t, root, testCommPath+"contacts.json", []byte("stale"))
	blocker := filepath.Join(root, commRoleControl, "ws01", "contacts.json")
	if err := os.MkdirAll(blocker, 0700); err != nil {
		t.Fatal(err)
	}
	checkOfflineRefresh(t, root, 2, "ws01")
	// One blocked directory must not prevent later updates, including
	// a legacy record still being torn down.
	want := `{"contacts": [{"name": "旧格式", "agent": "claude"}], "group": false}` + "\n"
	if got := string(offlineTestGet(t, root, commRoleControl+"ws03"+leaf)); got != want {
		t.Fatal(got)
	}
	for _, name := range []string{"ws05", "ws03/target-home", "ws03/mode.json", "ws03/off"} {
		if _, err := os.Lstat(filepath.Join(root, commRoleControl, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("recreated control path", name, err)
		}
	}
	roster := filepath.Join(root, testCommPath, "contacts.json")
	before, err := os.Stat(roster)
	if err != nil {
		t.Fatal(err)
	}
	checkOfflineRefresh(t, root, 0, "ws01")
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	checkOfflineRefresh(t, root, 1)
	checkOfflineRefresh(t, root, 0)
	if got := string(offlineTestGet(t, root, commRoleControl+"ws01"+leaf)); got != want {
		t.Fatal(got)
	}
	if after, err := os.Stat(roster); err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("rewrote an unchanged roster", err)
	}
	for name, data := range untouched {
		if !bytes.Equal(offlineTestGet(t, root, name), data) {
			t.Fatal("refresh changed", name)
		}
	}
}

func TestOfflineRootRefreshFeatures(t *testing.T) {
	root := newOfflineTest(t)
	state := offlineTestGet(t, root, testStatePath)
	// A missing control directory must remain missing.
	checkOfflineRefresh(t, root, 0)
	if _, err := os.Stat(filepath.Join(root, commRoleControl)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created the parent of the control directory", err)
	}
	const roster = testCommPath + "contacts.json"
	offlineTestPut(t, root, roster, nil)
	checkOfflineRefresh(t, root, 1)
	full := offlineTestGet(t, root, roster)
	if !bytes.Contains(full, []byte("项目组")) || !bytes.Contains(full, []byte("小李")) {
		t.Fatal("default roster lost saved choices")
	}
	for _, tc := range []struct {
		limits string
		want   string
	}{
		{"COMM=group\n", `{"contacts": [], "groups": [{"name": "项目组", "self": "助手", "members": ["甲"], "agent": "codex"}], "private": false}`},
		{"COMM=group\nCOMM=private\n", `{"contacts": [], "private": false, "group": false}`},
		{"COMM=private\n", `{"contacts": [{"name": "主控", "agent": "claude"}, {"name": "小李", "agent": "codex", "model": "test", "effort": "high"}], "group": false}`},
	} {
		offlineTestPut(t, root, testLimits, []byte(tc.limits))
		checkOfflineRefresh(t, root, 1)
		if got := string(offlineTestGet(t, root, roster)); got != tc.want+"\n" {
			t.Fatalf("%q: %s", tc.limits, got)
		}
	}
	offlineTestPut(t, root, testLimits, []byte("COMM=private,group\n"))
	checkOfflineRefresh(t, root, 1)
	if !bytes.Equal(full, offlineTestGet(t, root, roster)) || !bytes.Equal(state, offlineTestGet(t, root, testStatePath)) {
		t.Fatal("refresh lost hidden choices or changed inventory")
	}
}

func TestOfflineRootRefreshGuards(t *testing.T) {
	root := newOfflineTest(t)
	const roster = testCommPath + "contacts.json"
	offlineTestPut(t, root, roster, []byte("keep"))
	offlineTestRun(t, root, "", 2, "fw-compat", "ws02")
	offlineTestPut(t, root, offlineStateDir+"/"+offlineLock, nil)
	offlineTestRun(t, root, "", 5, "fw-compat")
	if err := os.Remove(filepath.Join(root, offlineStateDir, offlineLock)); err != nil {
		t.Fatal(err)
	}
	offlineTestPut(t, root, testLimits, []byte{0xff})
	offlineTestRun(t, root, "", 3, "fw-compat")
	offlineTestPut(t, root, testLimits, []byte("COMM=group\n"))
	if err := os.Link(filepath.Join(root, roster), filepath.Join(root, "alias")); err != nil {
		t.Skip("hard links unavailable", err)
	}
	checkOfflineRefresh(t, root, 0, "ws02")
	offlineTestPut(t, root, "study/host.json", nil)
	offlineTestRun(t, root, "", 3, "fw-compat")
	for _, name := range []string{roster, "alias"} {
		if string(offlineTestGet(t, root, name)) != "keep" {
			t.Fatal("modified linked roster")
		}
	}
}
