package workspace

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOfflineRootComputeRepublishesOnlyPairedSlots(t *testing.T) {
	root := newOfflineTest(t)
	offlineTestPut(t, root, testLimits, []byte("COMPUTE=task\nCOMPUTE_STATIONS=1\n"))
	offlineTestPut(t, root, testRegistry, []byte(`{"mode":"single","slots":{"2":{"label":"旧名","expires":"2023-11-14T22:13:20Z"},"3":{"label":"保留"}}}`))
	offlineTestPut(t, root, testPublished, []byte(`{"v":1,"mode":"single","max":3,"stations":[{"slot":2,"label":"旧名","expires":"2023-11-14T22:13:20Z","expired":false}]}`))
	const policy = "var/lib/workspace-compute/ws07/policy.json"
	offlineTestPut(t, root, policy, []byte(`{"server":["task"],"set":[]}`))
	state := offlineTestGet(t, root, testStatePath)
	out := offlineTestRun(t, root, `{"mode":"multi","labels":{"1":" 预留 ","2":"工作电脑","3":""}}`, 0, "compute", "stations", "ws07").(StationSettings)
	if out.ID != "ws07" || out.Mode != "multi" || len(out.Labels) != 3 || out.Labels[1] != "预留" ||
		out.Labels[2] != "工作电脑" || out.Labels[3] != "" {
		t.Fatal(out)
	}
	got := offlineTestGet(t, root, testPublished)
	if string(got) != `{"max": 1, "mode": "multi", "stations": [{"expired": true, "expires": "2023-11-14T22:13:20Z", "label": "工作电脑", "slot": 2}], "v": 1}`+"\n" {
		t.Fatal(string(got))
	}
	meta := offlineTestGet(t, root, testRegistry)
	if string(meta) != `{"mode": "multi", "slots": {"1": {"label": "预留"}, "2": {"expires": "2023-11-14T22:13:20Z", "label": "工作电脑"}}}`+"\n" {
		t.Fatal(string(meta))
	}
	if string(offlineTestGet(t, root, policy)) != `{"server":["task"],"set":[]}` || !bytes.Equal(state, offlineTestGet(t, root, testStatePath)) {
		t.Fatal("changed the policy or workspace state")
	}
	m, err := LoadNativeState(state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.LoadHostProfile(offlineTestGet(t, root, testLimits)); err != nil {
		t.Fatal(err)
	}
	if err := m.LoadNativeStations("ws07", map[string][]byte{stationsRegistry: meta, stationsPublished: got, stationsPolicy: offlineTestGet(t, root, policy)}); err != nil {
		t.Fatal("station files could not be reloaded", err)
	}
}

func TestOfflineRootComputeChecksAndPreassignedLabels(t *testing.T) {
	root := newOfflineTest(t)
	const req = `{"labels":{"2":"机房"}}`
	offlineTestRun(t, root, req, 3, "compute", "stations", "ws07")
	offlineTestPut(t, root, testLimits, []byte("COMPUTE=task\n"))
	offlineTestRun(t, root, req, 3, "compute", "stations", "ws02")
	for _, patch := range []string{`{}`, `{"labels":{"4":"甲"}}`, `{"labels":{"2":"秘密/站"}}`,
		`{"mode":"single","mode":"multi"}`, `{"labels":{"1":"10.0.0.1"}}`} {
		offlineTestRun(t, root, patch, 2, "compute", "stations", "ws07")
	}
	offlineTestRun(t, root, req, 0, "compute", "stations", "ws07")
	meta := offlineTestGet(t, root, testRegistry)
	if string(meta) != `{"mode": "single", "slots": {"2": {"label": "机房"}}}`+"\n" {
		t.Fatal(string(meta))
	}
	if _, err := os.Stat(filepath.Join(root, "run")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created runtime directory on an unpaired copy")
	}
	offlineTestPut(t, root, testPublished, []byte(`{"v":1,"mode":"single","max":3,"stations":[{"slot":2,"label":"机房","expires":"2026-01-01T00:00:00Z","expired":false}]}`))
	offlineTestRun(t, root, `{"mode":"multi"}`, 6, "compute", "stations", "ws07")
	if !bytes.Equal(meta, offlineTestGet(t, root, testRegistry)) {
		t.Fatal("overwrote contradictory expiration records")
	}
	// A late failure can leave an older mode and labels visible in run.
	// Reapply the committed administrative values without pairing any slot.
	offlineTestPut(t, root, testPublished, []byte(`{"v":1,"mode":"multi","max":3,"stations":[{"slot":2,"label":"旧名","expires":null,"expired":false}]}`))
	offlineTestRun(t, root, `{"labels":{}}`, 0, "compute", "stations", "ws07")
	got := offlineTestGet(t, root, testPublished)
	if !bytes.Contains(got, []byte(`"label": "机房"`)) || !bytes.Contains(got, []byte(`"mode": "single"`)) {
		t.Fatal("stale projection was not repaired", string(got))
	}
}
