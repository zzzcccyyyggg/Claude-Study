package workspace

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const (
	statusRegistry = "var/lib/workspace-compute/ws07/"
	statusSnapshot = "study/stations/ws07.json"
)

type unexpectedStatusInput struct{ t *testing.T }

func (r unexpectedStatusInput) Read([]byte) (int, error) {
	r.t.Fatal("status tried to read stdin")
	return 0, nil
}

func checkOfflineStatus(t *testing.T, root, want string) {
	t.Helper()
	out, err := runOfflineRoot(root, []string{"compute", "status", "ws07"}, unexpectedStatusInput{t}, offlineTestClock)
	must(t, err)
	data, err := json.Marshal(out)
	must(t, err)
	var a, b any
	must(t, json.Unmarshal(data, &a))
	must(t, json.Unmarshal([]byte(want), &b))
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("status = %s\nwant %s", data, want)
	}
}

func TestOfflineRootComputeStatusReadOnly(t *testing.T) {
	root := newOfflineTest(t)
	// Read through an indexed backup. Neither the recorded clock nor the
	// old online flags are observations of a currently connected machine.
	input := map[string]string{
		testLimits:                     "COMPUTE=task,native,script\nCOMPUTE_STATIONS=1\n",
		"study/host.json":              "{}",
		"study/session.bin":            "DO_NOT_REPLAY",
		testRegistry:                   `{"mode":"multi","slots":{"1":{"label":"电脑甲"},"2":{"label":"预留"},"3":{"label":"电脑乙","expires":"2023-11-14T22:13:20Z"}}}`,
		testPublished:                  `{"v":1,"mode":"multi","max":3,"stations":[{"slot":1,"label":"电脑甲","expires":null,"expired":true},{"slot":3,"label":"电脑乙","expires":"2023-11-14T22:13:20Z","expired":false}]}`,
		statusSnapshot:                 `{"v":1,"stations":[{"slot":1,"online":true,"paused":true},{"slot":3,"online":true,"paused":false}],"pending":{"serial":1,"slots":[{"slot":2,"pairId":"0000000000000001","stationDays":30,"expires":"2025-01-01T00:00:00Z"}]}}`,
		statusRegistry + "policy.json": `{"set":["script","task","task","UNKNOWN"],"server":[],"extra":"DO_NOT_ECHO"}`,
		statusRegistry + "seen.json":   `{"lastOnline":"2023-11-13T00:01:02Z","lastXfer":{"at":"2023-11-13T00:00:01Z","kind":"put","bytes":9,"ms":2,"path":"DO_NOT_ECHO"}}`,
		statusRegistry + "seen-2.json": `{"lastOnline":"2023-11-14T00:00:00Z"}`,
		statusRegistry + "seen-3.json": `{"lastOnline":"broken","lastXfer":{"kind":"get","bytes":21,"ms":4,"at":"2023-11-14T22:10:00Z"}}`,
	}
	for key, value := range input {
		offlineTestPut(t, root, key, []byte(value))
	}
	const want = `{
		"id":"ws07","mode":"multi","enabled":true,"valid":true,"maxStations":1,
		"server":["task","script","native"],"set":["task","script"],
		"paired":true,"online":false,"waiting":false,"lastOnline":"2023-11-13T00:01:02Z",
		"last_xfer":{"at":"2023-11-13T00:00:01Z","kind":"put","bytes":9,"ms":2},
		"stations":[
			{"slot":1,"label":"电脑甲","paired":true,"waiting":false,"online":false,"expires":null,"expired":false,
			 "lastOnline":"2023-11-13T00:01:02Z","last_xfer":{"at":"2023-11-13T00:00:01Z","kind":"put","bytes":9,"ms":2}},
			{"slot":2,"label":"预留","paired":false,"waiting":true,"online":false,
			 "pending":{"pairId":"0000000000000001","stationDays":30,"expires":"2025-01-01T00:00:00Z"}},
			{"slot":3,"label":"电脑乙","paired":true,"waiting":false,"online":false,"expired":true,"expires":"2023-11-14T22:13:20Z",
			 "last_xfer":{"kind":"get","bytes":21,"ms":4,"at":"2023-11-14T22:10:00Z"}}
		]}`
	state := offlineTestGet(t, root, testStatePath)
	checkOfflineStatus(t, root, want)
	checkOfflineStatus(t, root, want)
	for key, value := range input {
		if string(offlineTestGet(t, root, key)) != value {
			t.Fatal("status rewrote", key)
		}
	}
	if !bytes.Equal(state, offlineTestGet(t, root, testStatePath)) {
		t.Fatal("status rewrote the inventory")
	}
	offlineTestRun(t, root, `{"mode":"single"}`, 3, "compute", "stations", "ws07")
}

func TestOfflineRootComputeStatusDisabledAndVacant(t *testing.T) {
	root := newOfflineTest(t)
	offlineTestPut(t, root, testLimits, []byte("COMPUTE=script\nCOMPUTE_STATIONS=bad\n"))
	offlineTestPut(t, root, testRegistry, []byte(`{"mode":"bad","slots":{"1":{"label":" 备用 ","expires":"2000-01-01T00:00:00Z"}}}`))
	offlineTestPut(t, root, statusRegistry+"policy.json", []byte(`{"set":["task"]}`))
	offlineTestPut(t, root, statusRegistry+"seen.json", []byte(`{"lastOnline":"2023-11-14T00:00:00Z"}`))
	// Even a well-formed file at the real pairing leaf is outside this projection.
	offlineTestPut(t, root, statusRegistry+"pair.json", []byte(`{"pairId":"DO_NOT_ECHO","expires":"2050-01-01T00:00:00Z"}`))
	checkOfflineStatus(t, root, `{"id":"ws07","enabled":false,"valid":false,"mode":"single","maxStations":1,
		"server":[],"set":["task"],"paired":false,"waiting":false,"online":false,
		"stations":[{"slot":1,"label":"备用","paired":false,"waiting":false,"online":false}]}`)
	for _, name := range []string{"run", "study", offlineStateDir + "/" + offlineLock} {
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatal("created a file on a read-only query", name, err)
		}
	}
	offlineTestRun(t, root, "", 3, "compute", "status", "ws02")
	offlineTestRun(t, root, "", 7, "compute", "status", "ws05")
	offlineTestRun(t, root, `{"mode":"multi"}`, 3, "compute", "stations", "ws07")
}

func TestOfflineRootComputeStatusRejectsConflictingSources(t *testing.T) {
	root := newOfflineTest(t)
	offlineTestPut(t, root, testRegistry, []byte(`{"mode":"multi","slots":{"1":{"expires":"2001-01-01T00:00:00Z"}}}`))
	offlineTestPut(t, root, testPublished, []byte(`{"v":1,"mode":"multi","max":3,"stations":[{"slot":1,"label":"","expires":null,"expired":false}]}`))
	offlineTestRun(t, root, "", 6, "compute", "status", "ws07")
	offlineTestPut(t, root, testPublished, []byte(`{"v":1,"mode":"multi","max":3,"stations":[]}`))
	offlineTestPut(t, root, statusSnapshot, []byte(`{"v":1,"stations":[{"slot":1,"online":true,"paused":false}]}`))
	offlineTestRun(t, root, "", 6, "compute", "status", "ws07")
	offlineTestPut(t, root, statusSnapshot, []byte(`{"v":1,"stations":[]}`))
	offlineTestPut(t, root, statusRegistry+"policy.json", bytes.Repeat([]byte(" "), (32<<10)+1))
	offlineTestRun(t, root, "", 6, "compute", "status", "ws07")
}

func TestOfflineRootComputeStatusRejectsLinkedSeenFile(t *testing.T) {
	root := newOfflineTest(t)
	offlineTestPut(t, root, testPublished, []byte(`{"v":1,"mode":"single","max":3,"stations":[{"slot":1,"label":"Windows","expires":null,"expired":false}]}`))
	seen := statusRegistry + "seen.json"
	const original = `{"lastOnline":"2001-01-01T00:00:00Z"}`
	offlineTestPut(t, root, seen, []byte(original))
	other := filepath.Join(t.TempDir(), "other")
	if err := os.Link(filepath.Join(root, seen), other); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	offlineTestRun(t, root, "", 6, "compute", "status", "ws07")
	if got := offlineTestGet(t, root, seen); string(got) != original {
		t.Fatal("refusing a linked history rewrote it")
	}
	must(t, os.Remove(other))
	out := offlineTestRun(t, root, "", 0, "compute", "status", "ws07").(map[string]any)
	if out["lastOnline"] != "2001-01-01T00:00:00Z" || out["online"] != false {
		t.Fatal(out)
	}
}
