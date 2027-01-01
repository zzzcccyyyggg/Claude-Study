package workspace

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const (
	taskPolicyPath = "var/lib/workspace-compute/ws07/policy.json"
	taskLocalPath  = "study/stations/ws07.json"
	taskChoicePath = "home/sample7/.local/state/pc/station"
	taskEnable     = `{"tiers":["task"]}`
	taskDisable    = `{"tiers":[]}`
	taskAllowed    = `{"server": ["task"], "set": ["task"]}` + "\n"
	taskDenied     = `{"server": ["task"], "set": []}` + "\n"
)

func taskPolicyRoot(t *testing.T) string {
	t.Helper()
	root := newOfflineTest(t)
	offlineTestPut(t, root, testLimits, []byte("COMPUTE=task\nCOMPUTE_STATIONS=2\n"))
	return root
}

func TestOfflineRootTaskPolicyStandalone(t *testing.T) {
	root := taskPolicyRoot(t)
	state := offlineTestGet(t, root, testStatePath)
	for _, body := range []string{taskDisable, taskEnable, taskEnable, taskDisable} {
		result := offlineTestRun(t, root, body, 0, "compute", "set", "ws07").(ComputeSettings)
		want, tiers := taskDenied, []string{}
		if body == taskEnable {
			want, tiers = taskAllowed, []string{"task"}
		}
		if result.ID != "ws07" || result.Tiers == nil || !slices.Equal(result.Tiers, tiers) ||
			!slices.Equal(result.Server, []string{"task"}) || string(offlineTestGet(t, root, taskPolicyPath)) != want {
			t.Fatal(result)
		}
		v := offlineTestRun(t, root, "", 0, "compute", "status", "ws07").(map[string]any)
		if !slices.Equal(v["set"].([]string), tiers) || v["paired"] != false || v["online"] != false || v["waiting"] != false {
			t.Fatal(v)
		}
	}
	for _, path := range []string{testRegistry, "run", "home", "study"} {
		if _, err := os.Lstat(filepath.Join(root, path)); !os.IsNotExist(err) {
			t.Fatal("policy created a station artifact", path, err)
		}
	}
	if !bytes.Equal(state, offlineTestGet(t, root, testStatePath)) {
		t.Fatal("changed workspace inventory")
	}
	m, err := LoadNativeState(state)
	must(t, err)
	if m.LoadNativeStations("ws07", map[string][]byte{stationsPolicy: []byte(taskAllowed)}) == nil {
		t.Fatal("global importer accepted a standalone policy")
	}
}

func TestOfflineRootTaskPolicyPaired(t *testing.T) {
	root := taskPolicyRoot(t)
	files := map[string]string{
		testRegistry:   `{"mode":"multi","slots":{"1":{"label":"预留"},"2":{"label":"乙","expires":"2999-01-02T03:04:05Z"}}}`,
		testPublished:  `{"v":1,"mode":"multi","max":2,"stations":[{"slot":2,"label":"乙","expires":"2999-01-02T03:04:05Z","expired":false}]}`,
		taskChoicePath: "2\n",
		taskLocalPath:  `{"v":1,"stations":[{"slot":2,"online":false,"paused":true,"jobs":["done"]}]}`,
		"var/lib/workspace-compute/ws07/seen-2.json": `{"lastOnline":"2023-11-13T22:13:20Z"}`,
	}
	for path, data := range files {
		offlineTestPut(t, root, path, []byte(data))
	}
	for _, request := range []string{taskEnable, taskDisable} {
		offlineTestRun(t, root, request, 0, "compute", "set", "ws07")
		for path, data := range files {
			if string(offlineTestGet(t, root, path)) != data {
				t.Fatal("modified station evidence", path)
			}
		}
		v := offlineTestRun(t, root, "", 0, "compute", "status", "ws07").(map[string]any)
		rows := v["stations"].([]map[string]any)
		if len(rows) != 2 || rows[0]["paired"] != false || rows[1]["paired"] != true ||
			rows[1]["online"] != false || rows[1]["expires"] != "2999-01-02T03:04:05Z" {
			t.Fatal(v)
		}
	}
}

func TestOfflineRootTaskPolicyRefusesUnsupported(t *testing.T) {
	root := taskPolicyRoot(t)
	for _, request := range []string{"", `{}`, `{"tiers":null}`, `{"tiers":[],"slot":2}`, `{"tiers":[],"tiers":["task"]}`,
		`{"tiers":["task","task"]}`, `{"tiers":["other"]}`, taskEnable + strings.Repeat(" ", 4096)} {
		offlineTestRun(t, root, request, 2, "compute", "set", "ws07")
	}
	for _, request := range []string{`{"tiers":["task","script"]}`, `{"tiers":["native"]}`} {
		offlineTestRun(t, root, request, 3, "compute", "set", "ws07")
	}
	offlineTestRun(t, root, taskEnable, 3, "compute", "set", "ws02")
	offlineTestRun(t, root, taskEnable, 7, "compute", "set", "ws01")
	for _, limits := range []string{"", "COMPUTE=off", "COMPUTE=task,script", "COMPUTE=task,native",
		"COMPUTE=task\nCOMPUTE=task", "COMPUTE=task\nCOMPUTE_STATIONS=4",
		"COMPUTE=task\nCOMPUTE_STATIONS=1\nCOMPUTE_STATIONS=1", "COMPUTE=task\nUNKNOWN=x"} {
		offlineTestPut(t, root, testLimits, []byte(limits))
		offlineTestRun(t, root, taskEnable, 3, "compute", "set", "ws07")
	}
	if _, err := os.Stat(filepath.Join(root, "var/lib/workspace-compute")); !os.IsNotExist(err) {
		t.Fatal("rejected request created files")
	}
}

func TestOfflineRootTaskPolicyRefusesConflicts(t *testing.T) {
	for _, previous := range []string{"", `{}`, `{"server":["task"],"set":["native"]}`,
		`{"server":["task"],"set":[],"set":["task"]}`, `{"server":[],"set":[]}`} {
		root := taskPolicyRoot(t)
		offlineTestPut(t, root, taskPolicyPath, []byte(previous))
		offlineTestRun(t, root, taskEnable, 3, "compute", "set", "ws07")
		if string(offlineTestGet(t, root, taskPolicyPath)) != previous {
			t.Fatal("overwrote an ambiguous policy")
		}
	}
	for _, files := range []map[string]string{
		{"study/host.json": "{}"}, {"study/session.bin": "old"}, {taskChoicePath: "2"},
		{"var/lib/workspace-compute/ws07/seen-2.json": "{}"},
		{taskLocalPath: `{"v":1,"stations":[]}`},
		{testPublished: `{"v":1,"mode":"single","max":3,"stations":[]}`},
		{testPublished: `{"v":1,"mode":"single","max":3,"stations":[]}`,
			taskLocalPath: `{"v":1,"stations":[],"limitsPending":{"task":false}}`},
		{testRegistry: `{"mode":"multi","slots":{}}`, testPublished: `{"v":1,"mode":"single","max":2,"stations":[]}`},
	} {
		root := taskPolicyRoot(t)
		offlineTestPut(t, root, taskPolicyPath, []byte(taskDenied))
		for path, data := range files {
			offlineTestPut(t, root, path, []byte(data))
		}
		offlineTestRun(t, root, taskEnable, 3, "compute", "set", "ws07")
		if string(offlineTestGet(t, root, taskPolicyPath)) != taskDenied {
			t.Fatal("overwrote protected policy")
		}
	}
}

type changedTaskPolicyRequest struct {
	*strings.Reader
	swap func()
}

func (r *changedTaskPolicyRequest) Read(p []byte) (int, error) {
	if r.swap != nil {
		r.swap()
		r.swap = nil
	}
	return r.Reader.Read(p)
}

func TestOfflineRootTaskPolicyDetectsReplacement(t *testing.T) {
	for _, replace := range []string{testStatePath, testLimits, "study/host.json"} {
		root := taskPolicyRoot(t)
		offlineTestPut(t, root, taskPolicyPath, []byte(taskDenied))
		in := &changedTaskPolicyRequest{strings.NewReader(taskEnable), func() {
			data := []byte("COMPUTE=off\n")
			if replace == testStatePath {
				other := nativeFixture()
				other["ws07"]["user"] = "new_owner"
				data = nativeInput(t, other)
			}
			offlineTestPut(t, root, replace, data)
		}}
		_, err := runOfflineRoot(root, []string{"compute", "set", "ws07"}, in, offlineTestClock)
		if err == nil || in.swap != nil || string(offlineTestGet(t, root, taskPolicyPath)) != taskDenied {
			t.Fatal("stale policy grant", replace, err)
		}
	}
}

func TestOfflineRootTaskPolicyLinks(t *testing.T) {
	for _, kind := range []string{"hard-link", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			if kind == "symlink" && runtime.GOOS == "windows" {
				t.Skip("symlink test runs on Unix")
			}
			root := taskPolicyRoot(t)
			other := bridgeHomeDir(t)
			offlineTestPut(t, other, "other", []byte(taskDenied))
			path := filepath.Join(root, taskPolicyPath)
			must(t, os.MkdirAll(filepath.Dir(path), 0700))
			link := os.Link
			if kind == "symlink" {
				link = os.Symlink
			}
			must(t, link(filepath.Join(other, "other"), path))
			offlineTestRun(t, root, taskEnable, 6, "compute", "set", "ws07")
			if string(offlineTestGet(t, other, "other")) != taskDenied || string(offlineTestGet(t, root, taskPolicyPath)) != taskDenied {
				t.Fatal("changed linked policy")
			}
			must(t, os.Remove(path))
			offlineTestRun(t, root, taskEnable, 0, "compute", "set", "ws07")
		})
	}
}
