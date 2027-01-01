package workspace

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const (
	relistRegistry = `{"mode":"multi","slots":{"1":{"label":"预留"},"2":{"label":"新名","expires":"2999-01-01T00:00:00Z"}}}`
	relistOld      = `{"v":1,"mode":"single","max":2,"stations":[{"slot":2,"label":"旧名","expires":"2999-01-01T00:00:00Z","expired":true}]}`
	relistNew      = `{"max": 1, "mode": "multi", "stations": [{"expired": true, "expires": "2999-01-01T00:00:00Z", "label": "新名", "slot": 2}], "v": 1}` + "\n"
)

// A failed second write in compute.stations can leave the private registry
// newer than the published copy. Reproduce the resulting files on any OS.
func relistRoot(t *testing.T) string {
	t.Helper()
	root := taskPolicyRoot(t)
	offlineTestPut(t, root, taskPolicyPath, []byte(taskAllowed))
	offlineTestPut(t, root, testRegistry, []byte(relistRegistry))
	offlineTestPut(t, root, testPublished, []byte(relistOld))
	return root
}

func TestOfflineRootComputeLimitsRepublish(t *testing.T) {
	root := relistRoot(t)
	const seen = "var/lib/workspace-compute/ws07/seen-2.json"
	unchanged := map[string]string{
		testRegistry: relistRegistry, taskChoicePath: "2\n",
		testStatePath: string(offlineTestGet(t, root, testStatePath)),
		taskLocalPath: `{"v":1,"stations":[{"slot":2,"online":false,"paused":true}]}`,
		seen:          `{"lastOnline":"2023-11-13T22:13:20Z"}`,
	}
	for path, data := range unchanged {
		offlineTestPut(t, root, path, []byte(data))
	}
	// Neither an administrative grant change nor the general importer
	// accepts two conflicting documents.
	offlineTestRun(t, root, taskDisable, 3, "compute", "set", "ws07")
	m, err := LoadNativeState(offlineTestGet(t, root, testStatePath))
	must(t, err)
	_, err = m.LoadHostProfile(offlineTestGet(t, root, testLimits))
	must(t, err)
	if m.LoadNativeStations("ws07", map[string][]byte{stationsRegistry: []byte(relistRegistry), stationsPublished: []byte(relistOld), stationsPolicy: []byte(taskAllowed)}) == nil {
		t.Fatal("global loader accepted incompatible publication")
	}
	offlineTestPut(t, root, testLimits, []byte("COMPUTE=off\nCOMPUTE_STATIONS=1\n"))
	checkOfflineLimits(t, root, 0, 1)
	if got := string(offlineTestGet(t, root, testPublished)); got != relistNew {
		t.Fatal("lost a slot, registered a reserved label or revived a revoked slot", got)
	}
	if string(offlineTestGet(t, root, taskPolicyPath)) != disabledTaskPolicy {
		t.Fatal("failed to apply the lower ceiling")
	}
	before, err := os.Stat(filepath.Join(root, testPublished))
	must(t, err)
	checkOfflineLimits(t, root, 0, 0)
	after, err := os.Stat(filepath.Join(root, testPublished))
	must(t, err)
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("rewrote unchanged publication")
	}
	offlineTestPut(t, root, testLimits, []byte("COMPUTE=task\nCOMPUTE_STATIONS=1\n"))
	checkOfflineLimits(t, root, 0, 1)
	if string(offlineTestGet(t, root, taskPolicyPath)) != taskDenied || string(offlineTestGet(t, root, testPublished)) != relistNew {
		t.Fatal("enabled a previously withdrawn grant")
	}
	for path, data := range unchanged {
		if string(offlineTestGet(t, root, path)) != data {
			t.Fatal("changed", path)
		}
	}
}

func TestOfflineRootComputeLimitsRepublishGuards(t *testing.T) {
	for _, tc := range []struct{ name, path, data string }{
		{"different-deadline", testRegistry, `{"mode":"multi","slots":{"2":{"label":"新名","expires":"2998-01-01T00:00:00Z"}}}`},
		{"deleted-deadline", testRegistry, `{"mode":"multi","slots":{"2":{"label":"新名"}}}`},
		{"unknown-deadline", testRegistry, `{"mode":"multi","slots":{"2":{"label":"新名","expires":"2999-01-01T00:00:00Z"},"3":{"expires":"2001-01-01T00:00:00Z"}}}`},
		{"missing-evidence", testPublished, `{"v":1,"mode":"single","max":2,"stations":[]}`},
		{"extra-slot", testPublished, `{"v":1,"mode":"single","max":2,"stations":[{"slot":2,"label":"旧名","expires":"2999-01-01T00:00:00Z","expired":true},{"slot":3,"label":"其他","expires":null,"expired":false}]}`},
		{"bad-slot", testPublished, `{"v":1,"mode":"single","max":2,"stations":[{"slot":9,"label":"旧名","expires":null,"expired":false}]}`},
		{"ambiguous-label", testRegistry, `{"mode":"multi","slots":{"2":{"label":"新名","label":"旧名","expires":"2999-01-01T00:00:00Z"}}}`},
		{"pending", taskLocalPath, `{"v":1,"stations":[{"slot":2,"online":false,"paused":false}],"pending":{"serial":1,"slots":[{"slot":3,"pairId":"0000000000000001","stationDays":1,"expires":"2999-01-01T00:00:00Z"}]}}`},
		{"limits-pending", taskLocalPath, `{"v":1,"stations":[{"slot":2,"online":false,"paused":false}],"limitsPending":{"task":false}}`},
		{"other-owner", taskLocalPath, `{"v":1,"stations":[{"slot":1,"online":false,"paused":false}]}`},
		{"unpaired-telemetry", "var/lib/workspace-compute/ws07/seen.json", `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := relistRoot(t)
			offlineTestPut(t, root, tc.path, []byte(tc.data))
			offlineTestPut(t, root, testLimits, []byte("COMPUTE=off\n"))
			reg, pub := offlineTestGet(t, root, testRegistry), offlineTestGet(t, root, testPublished)
			checkOfflineLimits(t, root, 0, 0, "ws07")
			if !bytes.Equal(reg, offlineTestGet(t, root, testRegistry)) || !bytes.Equal(pub, offlineTestGet(t, root, testPublished)) || string(offlineTestGet(t, root, taskPolicyPath)) != taskAllowed {
				t.Fatal("changed ambiguous station data")
			}
		})
	}
}

func TestOfflineRootComputeLimitsRepublishSingleField(t *testing.T) {
	for _, tc := range []struct{ mode, label string }{{"multi", "旧名"}, {"single", "新名"}} {
		t.Run(tc.mode, func(t *testing.T) {
			root := relistRoot(t)
			reg := `{"mode":"` + tc.mode + `","slots":{"2":{"label":"` + tc.label + `"}}}`
			offlineTestPut(t, root, testRegistry, []byte(reg))
			offlineTestPut(t, root, testPublished, []byte(`{"v":1,"mode":"single","max":2,"stations":[{"slot":2,"label":"旧名","expires":null,"expired":false}]}`))
			before, err := os.Stat(filepath.Join(root, taskPolicyPath))
			must(t, err)
			checkOfflineLimits(t, root, 0, 1)
			checkOfflineLimits(t, root, 0, 0)
			after, err := os.Stat(filepath.Join(root, taskPolicyPath))
			must(t, err)
			if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) || string(offlineTestGet(t, root, taskPolicyPath)) != taskAllowed {
				t.Fatal("rewrote policy on a display-only change")
			}
			want := `{"max": 2, "mode": "` + tc.mode + `", "stations": [{"expired": false, "expires": null, "label": "` + tc.label + `", "slot": 2}], "v": 1}` + "\n"
			if string(offlineTestGet(t, root, testRegistry)) != reg || string(offlineTestGet(t, root, testPublished)) != want {
				t.Fatal("failed to reconcile only the changed field")
			}
		})
	}
}

func TestOfflineRootComputeLimitsRepublishConflict(t *testing.T) {
	root := relistRoot(t)
	base, err := offlineRoot(root)
	must(t, err)
	defer base.Close()
	dir, err := offlineDir(base, "var/lib/workspace-compute/ws07", false)
	must(t, err)
	defer dir.Close()
	run, err := offlineDir(base, "run/workspace-compute/ws07", false)
	must(t, err)
	defer run.Close()
	policy, err := offlineRead(dir, "policy.json", 32<<10)
	must(t, err)
	previous, err := offlineRead(run, "stations.json", 32<<10)
	must(t, err)
	files := map[string][]byte{stationsRegistry: []byte(relistRegistry), stationsPublished: previous.data, stationsPolicy: policy.data}
	candidate, err := republishTaskInputs(files)
	must(t, err)
	if string(files[stationsPublished]) != relistOld || bytes.Equal(candidate[stationsPublished], previous.data) {
		t.Fatal("repair mutated its evidence")
	}
	// A newer owner decision arrives after validation. The attempted
	// publication must roll back without undoing the owner's revocation.
	offlineTestPut(t, root, taskPolicyPath, []byte(taskDenied))
	changed, err := commitTaskLimits(dir, run, policy, previous, []byte(disabledTaskPolicy), candidate[stationsPublished])
	if changed || !errors.Is(err, ErrHomeConflict) ||
		string(offlineTestGet(t, root, testPublished)) != relistOld || string(offlineTestGet(t, root, taskPolicyPath)) != taskDenied {
		t.Fatal("concurrent policy change lost or publication not rolled back", err)
	}
	checkOfflineLimits(t, root, 0, 1)
	if !bytes.Equal(offlineTestGet(t, root, testPublished), candidate[stationsPublished]) || string(offlineTestGet(t, root, taskPolicyPath)) != taskDenied {
		t.Fatal("retry did not respect the newer policy")
	}
}
