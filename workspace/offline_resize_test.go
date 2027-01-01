package workspace

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	testUnits        = "etc/systemd/system/"
	testQuotaRequest = `{"cpus":4,"memoryMB":6144}`
)

// Read the archived templates only as text. Derive the expected bytes
// independently of the quota editor, including the custom workspace home.
func testOriginalQuotaUnit(t *testing.T, suffix string, cpus, mem int) []byte {
	t.Helper()
	template, err := os.ReadFile(filepath.Join("..", "recovered", "original-deployment", "usr", "local", "lib",
		"workspace-mgr", "templates", "wsNN"+suffix))
	if err != nil {
		t.Fatal(err)
	}
	return []byte(strings.NewReplacer(
		"WSHOME", "/home/sample7", "WSUSER", "sample7", "wsNN", "ws07",
		"PORT", "7774", "10.200.N.", "10.200.6.", "CPUQUOTA", strconv.Itoa(100*cpus)+"%",
		"MEMMAX", strconv.Itoa(mem)+"M", "MEMHIGH", strconv.Itoa(mem*5/6)+"M",
		"MEMFILES", strconv.Itoa(mem/4)+"M", "TASKSMAX", strconv.Itoa(max(cpus*512, 1024)),
	).Replace(string(template)))
}

func newOfflineResize(t *testing.T) string {
	t.Helper()
	root := newOfflineTest(t)
	rows := nativeFixture()
	rows["ws07"]["state"] = "stopped"
	offlineTestPut(t, root, testStatePath, nativeInput(t, rows))
	offlineTestPut(t, root, "proc/cpuinfo", []byte("processor : 0\nprocessor : 1\nprocessor : 2\nprocessor : 3\n"))
	offlineTestPut(t, root, "proc/meminfo", []byte("MemTotal: 8388608 kB\n"))
	offlineTestPut(t, root, testLimits, []byte("HOST_RESERVE_MB=2048\n"))
	for _, suffix := range []string{".service", ".slice", "-files.service"} {
		offlineTestPut(t, root, testUnits+"ws07"+suffix, testOriginalQuotaUnit(t, suffix, 3, 4096))
	}
	return root
}

func checkOfflineResize(t *testing.T, root string, cpus, memory int) {
	t.Helper()
	for _, suffix := range []string{".service", ".slice", "-files.service"} {
		got := offlineTestGet(t, root, testUnits+"ws07"+suffix)
		if !bytes.Equal(got, testOriginalQuotaUnit(t, suffix, cpus, memory)) {
			t.Fatalf("unit differs from original template: %s", suffix)
		}
	}
}

func TestOfflineRootResizeOriginalTemplatesAndLimits(t *testing.T) {
	root := newOfflineResize(t)
	original := offlineTestGet(t, root, testStatePath)
	for _, tc := range []struct {
		body string
		code int
	}{
		{`{"cpus":2}`, 2}, {`{"cpus":1,"cpus":4,"memoryMB":5000}`, 2}, {testQuotaRequest + strings.Repeat(" ", 512), 2},
		{`{"cpus":5,"memoryMB":6144}`, 3}, {`{"cpus":3,"memoryMB":6145}`, 3},
		{`{"cpus":3,"memoryMB":4096}`, 3},
	} {
		offlineTestRun(t, root, tc.body, tc.code, "set-resources", "ws07")
	}
	offlineTestRun(t, root, "bad", 3, "set-resources", "ws02")
	offlineTestRun(t, root, "bad", 7, "set-resources", "ws01")
	offlineTestPut(t, root, testLimits, []byte("HOST_RESERVE_MB=oops\n"))
	offlineTestRun(t, root, testQuotaRequest, 3, "set-resources", "ws07")
	offlineTestPut(t, root, testLimits, []byte("HOST_RESERVE_MB=2048\n"))
	if !bytes.Equal(original, offlineTestGet(t, root, testStatePath)) {
		t.Fatal("preconditions changed state")
	}
	checkOfflineResize(t, root, 3, 4096)
	offlineTestPut(t, root, testUnits+"ws02.service", []byte("unchanged"))
	result := offlineTestRun(t, root, testQuotaRequest, 0, "set-resources", "ws07").(Resources)
	if result != (Resources{ID: "ws07", CPUs: 4, MemoryMB: 6144}) {
		t.Fatal(result)
	}
	checkOfflineResize(t, root, 4, 6144)
	if string(offlineTestGet(t, root, testUnits+"ws02.service")) != "unchanged" {
		t.Fatal("unrelated unit changed")
	}
	m, err := LoadNativeState(offlineTestGet(t, root, testStatePath))
	if err != nil {
		t.Fatal(err)
	}
	w, _ := m.Get("ws07")
	if w.CPUs != 4 || w.MemoryMB != 6144 || w.State != "stopped" || w.User != "sample7" {
		t.Fatal(w)
	}
}

func TestOfflineRootResizeRestoresOnLateStateConflict(t *testing.T) {
	root := newOfflineResize(t)
	dir, err := offlineRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	stateDir, err := offlineDir(dir, offlineStateDir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer stateDir.Close()
	before, err := offlineRead(stateDir, "state.json", 512<<10)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := LoadNativeState(before.data)
	if err != nil {
		t.Fatal(err)
	}
	ctl := offlineControl{root: dir, stateDir: stateDir, state: before, manager: manager, now: offlineTestClock()}
	// Another editor has modified state after this command read it. The
	// conflict can only be detected at the final write, after all three units.
	concurrent := append(bytes.Clone(before.data), '\n')
	offlineTestPut(t, root, testStatePath, concurrent)
	rec, _ := manager.Get("ws07")
	_, err = ctl.resize(rec, []byte(testQuotaRequest))
	var failure *SetupError
	if !errors.As(err, &failure) || failure.Code != 6 || failure.Step != "状态文件校验" {
		t.Fatal(err)
	}
	checkOfflineResize(t, root, 3, 4096)
	if !bytes.Equal(offlineTestGet(t, root, testStatePath), concurrent) {
		t.Fatal("overwrote the concurrent update")
	}
}

func TestOfflineRootResizeUnmanagedAmbiguousAndMissing(t *testing.T) {
	root := newOfflineResize(t)
	before := offlineTestGet(t, root, testStatePath)
	for _, bad := range []string{"unmanaged", inventoryMarker + "\n[Service]\nMemoryMax=256M\nMemoryMax=512M\nTasksMax=512\n"} {
		offlineTestPut(t, root, testUnits+"ws07-files.service", []byte(bad))
		offlineTestRun(t, root, testQuotaRequest, 6, "set-resources", "ws07")
		if !bytes.Equal(before, offlineTestGet(t, root, testStatePath)) ||
			!bytes.Equal(testOriginalQuotaUnit(t, ".service", 3, 4096), offlineTestGet(t, root, testUnits+"ws07.service")) {
			t.Fatal("changed inventory or earlier unit on conflict")
		}
	}
	name := filepath.Join(root, testUnits, "ws07-files.service")
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	offlineTestRun(t, root, testQuotaRequest, 0, "set-resources", "ws07")
	if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created absent file unit")
	}
}
