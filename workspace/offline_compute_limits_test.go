package workspace

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

const disabledTaskPolicy = `{"server": [], "set": []}` + "\n"

func checkOfflineLimits(t *testing.T, root string, contacts, work int, failed ...string) {
	t.Helper()
	got := offlineTestRun(t, root, "", 0, "fw-compat").(offlineRefreshResult)
	if got.Scope != "offline-contact-and-compute-files-only" || got.CommControl != contacts ||
		got.ComputeLimits != work || !slices.Equal(got.Failed, failed) {
		t.Fatalf("refresh %+v, want contacts=%d work=%d failed=%v", got, contacts, work, failed)
	}
}

func TestOfflineRootComputeLimitsDisableReenable(t *testing.T) {
	root := taskPolicyRoot(t)
	untouched := map[string]string{
		testStatePath:  string(offlineTestGet(t, root, testStatePath)),
		testRegistry:   `{"mode":"multi","slots":{"1":{"label":"预留"},"2":{"label":"乙","expires":"2001-01-01T00:00:00Z"},"3":{"label":"丙","expires":"2999-01-01T00:00:00Z"}}}`,
		taskLocalPath:  `{"v":1,"stations":[{"slot":2,"online":false,"paused":false},{"slot":3,"online":true,"paused":false}]}`,
		taskChoicePath: "3\n",
		"var/lib/workspace-compute/ws07/seen-2.json": `{"lastOnline":"2023-11-13T22:13:20Z"}`,
		"var/lib/workspace-compute/ws07/unrelated":   "keep",
	}
	for path, data := range untouched {
		offlineTestPut(t, root, path, []byte(data))
	}
	offlineTestPut(t, root, taskPolicyPath, []byte(taskAllowed))
	offlineTestPut(t, root, testLimits, []byte("COMPUTE=off\nCOMPUTE_STATIONS=1\n"))
	offlineTestPut(t, root, testPublished, []byte(`{"v":1,"mode":"multi","max":3,"stations":[{"slot":2,"label":"乙","expires":"2001-01-01T00:00:00Z","expired":false},{"slot":3,"label":"丙","expires":"2999-01-01T00:00:00Z","expired":true}]}`))
	checkOfflineLimits(t, root, 0, 1)
	want := `{"max": 1, "mode": "multi", "stations": [{"expired": true, "expires": "2001-01-01T00:00:00Z", "label": "乙", "slot": 2}, {"expired": true, "expires": "2999-01-01T00:00:00Z", "label": "丙", "slot": 3}], "v": 1}` + "\n"
	if got := string(offlineTestGet(t, root, testPublished)); got != want {
		t.Fatal("changed slots, lost expiry or revived a revoked slot", got)
	}
	if string(offlineTestGet(t, root, taskPolicyPath)) != disabledTaskPolicy {
		t.Fatal("retained a grant after disabling compute")
	}
	offlineTestPut(t, root, testLimits, []byte("COMPUTE=task\nCOMPUTE_STATIONS=3\n"))
	checkOfflineLimits(t, root, 0, 1)
	if string(offlineTestGet(t, root, taskPolicyPath)) != taskDenied {
		t.Fatal("re-enabling the installation resurrected a grant")
	}
	for _, file := range []string{testPublished, taskPolicyPath} {
		path := filepath.Join(root, file)
		before, err := os.Stat(path)
		must(t, err)
		checkOfflineLimits(t, root, 0, 0)
		after, err := os.Stat(path)
		must(t, err)
		if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
			t.Fatal("unchanged document rewritten", file)
		}
	}
	for path, data := range untouched {
		if string(offlineTestGet(t, root, path)) != data {
			t.Fatal("refresh modified", path)
		}
	}
}

func TestOfflineRootComputeLimitsMixedFailuresAndRetry(t *testing.T) {
	root := bridgeHomeDir(t)
	rows := nativeFixture()
	for id, state := range map[string]string{"ws01": "stopped", "ws03": "destroying", "ws04": "destroyed", "ws05": "failed", "ws06": "running"} {
		rows[id] = map[string]any{"state": state, "port": 7767 + int(id[3]-'0'), "createdAt": nativeEpoch, "updatedAt": nativeEpoch}
	}
	offlineTestPut(t, root, testStatePath, nativeInput(t, rows))
	offlineTestPut(t, root, testLimits, []byte("COMM=group\nCOMPUTE=off\nCOMPUTE_STATIONS=1\n"))
	policy := func(id string) string { return "var/lib/workspace-compute/" + id + "/policy.json" }
	for _, id := range []string{"ws02", "ws03", "ws04", "ws05", "ws06", "ws07"} {
		offlineTestPut(t, root, policy(id), []byte(taskAllowed))
	}
	offlineTestPut(t, root, policy("ws01"), []byte("bad"))
	offlineTestPut(t, root, "run/workspace-compute/ws06/stations.json", []byte(`{"v":1,"mode":"single","max":3,"stations":[]}`))
	const pending = "study/stations/ws06.json"
	offlineTestPut(t, root, pending, []byte(`{"v":1,"stations":[],"limitsPending":{"task":false}}`))
	blocked := filepath.Join(root, testCommPath, "contacts.json")
	must(t, os.MkdirAll(blocked, 0700))
	checkOfflineLimits(t, root, 0, 2, "ws01", "ws02", "ws06")
	for _, id := range []string{"ws02", "ws03", "ws04", "ws06"} {
		if string(offlineTestGet(t, root, policy(id))) != taskAllowed {
			t.Fatal("changed an ineligible record", id)
		}
	}
	must(t, os.Remove(blocked))
	offlineTestPut(t, root, policy("ws01"), []byte(taskAllowed))
	offlineTestPut(t, root, pending, []byte(`{"v":1,"stations":[]}`))
	checkOfflineLimits(t, root, 1, 2)
	checkOfflineLimits(t, root, 0, 0)
	for _, id := range []string{"ws01", "ws05", "ws06", "ws07"} {
		if string(offlineTestGet(t, root, policy(id))) != disabledTaskPolicy {
			t.Fatal("missed retry", id)
		}
	}
	for _, path := range []string{policy("ws08"), testRegistry, testPublished} {
		if _, err := os.Stat(filepath.Join(root, path)); !os.IsNotExist(err) {
			t.Fatal("created missing station file", path)
		}
	}
}

func TestOfflineRootComputeLimitsStrictProfiles(t *testing.T) {
	root := taskPolicyRoot(t)
	offlineTestPut(t, root, taskPolicyPath, []byte(taskAllowed))
	for _, value := range []string{"COMPUTE=task,native", "COMPUTE=task,script", "COMPUTE=off\nCOMPUTE=task",
		"COMPUTE=unknown", "COMPUTE=off\nCOMPUTE_STATIONS=4", "COMPUTE=off\nCOMPUTE_STATIONS=1\nCOMPUTE_STATIONS=2"} {
		offlineTestPut(t, root, testLimits, []byte(value))
		checkOfflineLimits(t, root, 0, 0, "ws07")
		if string(offlineTestGet(t, root, taskPolicyPath)) != taskAllowed {
			t.Fatal("overwrote an unsupported profile")
		}
	}
	offlineTestPut(t, root, testLimits, []byte("COMM=private\n"))
	checkOfflineLimits(t, root, 0, 1)
	if string(offlineTestGet(t, root, taskPolicyPath)) != disabledTaskPolicy {
		t.Fatal("missing COMPUTE did not default to off")
	}
	for _, policy := range []string{`{}`, `{"server":["task","script"],"set":["task"]}`,
		`{"server":["task"],"set":[],"set":["task"]}`, `{"server":[],"set":["task"]}`} {
		offlineTestPut(t, root, taskPolicyPath, []byte(policy))
		checkOfflineLimits(t, root, 0, 0, "ws07")
		if string(offlineTestGet(t, root, taskPolicyPath)) != policy {
			t.Fatal("silently repaired invalid policy")
		}
	}
}

func TestOfflineRootComputeLimitsRollback(t *testing.T) {
	root := taskPolicyRoot(t)
	offlineTestPut(t, root, taskPolicyPath, []byte(taskAllowed))
	offlineTestPut(t, root, testPublished, []byte("old publication"))
	base, err := offlineRoot(root)
	must(t, err)
	defer base.Close()
	dir, err := offlineDir(base, "var/lib/workspace-compute/ws07", false)
	must(t, err)
	defer dir.Close()
	run, err := offlineDir(base, "run/workspace-compute/ws07", false)
	must(t, err)
	defer run.Close()
	before, err := offlineRead(dir, "policy.json", 4096)
	must(t, err)
	published, err := offlineRead(run, "stations.json", 4096)
	must(t, err)
	// Simulate another writer replacing the policy just before commit.
	offlineTestPut(t, root, taskPolicyPath, []byte(taskDenied))
	changed, err := commitTaskLimits(dir, run, before, published, []byte(disabledTaskPolicy), []byte("new publication"))
	if err == nil || changed || string(offlineTestGet(t, root, taskPolicyPath)) != taskDenied ||
		!bytes.Equal(offlineTestGet(t, root, testPublished), published.data) {
		t.Fatal("lost concurrent change or failed to restore publication", err)
	}
}

func TestOfflineRootComputeLimitsGuards(t *testing.T) {
	for _, marker := range []string{"study/session.bin", "study/host.json"} {
		root := taskPolicyRoot(t)
		offlineTestPut(t, root, taskPolicyPath, []byte(disabledTaskPolicy))
		offlineTestPut(t, root, marker, []byte("index"))
		offlineTestRun(t, root, "", 3, "fw-compat")
		if string(offlineTestGet(t, root, taskPolicyPath)) != disabledTaskPolicy {
			t.Fatal("modified a backup")
		}
	}
	for _, kind := range []string{"hard-link", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			if kind == "symlink" && runtime.GOOS == "windows" {
				t.Skip("symlink test runs on Unix")
			}
			root, other := taskPolicyRoot(t), bridgeHomeDir(t)
			offlineTestPut(t, root, taskPolicyPath, []byte(disabledTaskPolicy))
			offlineTestPut(t, other, "station", []byte(`{"v":1,"mode":"single","max":3,"stations":[]}`))
			path := filepath.Join(root, testPublished)
			must(t, os.MkdirAll(filepath.Dir(path), 0700))
			link := os.Link
			if kind == "symlink" {
				link = os.Symlink
			}
			must(t, link(filepath.Join(other, "station"), path))
			checkOfflineLimits(t, root, 0, 0, "ws07")
			if string(offlineTestGet(t, root, taskPolicyPath)) != disabledTaskPolicy {
				t.Fatal("updated policy despite a linked station list")
			}
			must(t, os.Remove(path))
			checkOfflineLimits(t, root, 0, 1)
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("recreated a publication without slot evidence")
			}
		})
	}
}
