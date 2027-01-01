package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func offlineTestPut(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	name := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func offlineTestGet(t *testing.T, root, rel string) []byte {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

const (
	testStatePath = offlineStateDir + "/state.json"
	testCommPath  = commRoleControl + "ws02/"
	testLimits    = "etc/workspace-mgr/limits.conf"
	testRegistry  = "var/lib/workspace-compute/ws07/stations.json"
	testPublished = "run/workspace-compute/ws07/stations.json"
)

func newOfflineTest(t *testing.T) string {
	t.Helper()
	root := bridgeHomeDir(t)
	rows := nativeFixture()
	rows["ws02"]["user"] = "comm_user"
	offlineTestPut(t, root, testStatePath, nativeInput(t, rows))
	return root
}

func offlineTestClock() time.Time { return time.UnixMilli(1700000000123) }

func offlineTestRun(t *testing.T, root, body string, code int, args ...string) any {
	t.Helper()
	out, err := runOfflineRoot(root, args, strings.NewReader(body), offlineTestClock)
	var step *SetupError
	var usage *UsageError
	var capacity *AllocationError
	got := 0
	switch {
	case err == nil:
	case errors.As(err, &step):
		got = step.Code
	case errors.As(err, &usage):
		got = usage.Code
	case errors.As(err, &capacity):
		got = capacity.Code
	default:
		t.Fatal(err)
	}
	if got != code {
		t.Fatalf("%v returned %d (%v), want %d", args, got, err, code)
	}
	if code != 0 {
		return err
	}
	return out
}

func TestOfflineRootSavedRosterModeAndComponent(t *testing.T) {
	root := newOfflineTest(t)
	const request = `{"contacts":[{"name":"甲","agent":"codex","model":"m-1","effort":"high"},{"name":"乙"}],"groups":[{"name":"测试群","self":"助手","members":["乙","丙"]}]}`
	state := offlineTestGet(t, root, testStatePath)
	offlineTestRun(t, root, "", 0, "wxbridge-mode", "ws02", "manual")
	mode := offlineTestGet(t, root, testCommPath+"mode.json")
	if string(mode) != `{"mode": "manual", "seq": 1700000000123}`+"\n" || !bytes.Equal(state, offlineTestGet(t, root, testStatePath)) {
		t.Fatal("mode affected inventory", string(mode))
	}
	offlineTestRun(t, root, request, 0, "set-contacts", "ws02")
	if home := string(offlineTestGet(t, root, testCommPath+"target-home")); home != "/home/sample7\n" {
		t.Fatal("target used a derived or untrusted field", home)
	}
	var saved struct {
		Workspaces map[string]map[string]any `json:"workspaces"`
	}
	if json.Unmarshal(offlineTestGet(t, root, testStatePath), &saved) != nil ||
		saved.Workspaces["ws02"]["updatedAt"] != "2023-11-14T22:13:20Z" ||
		saved.Workspaces["ws07"]["updatedAt"] != "2025-06-25T12:30:40Z" ||
		saved.Workspaces["ws02"]["contact"] != "甲" {
		t.Fatal(saved.Workspaces)
	}
	for _, option := range []string{"off", "on"} {
		result := offlineTestRun(t, root, "", 0, "set-component", "ws02", "wxbridge", option).(ComponentChange)
		if result.On != (option == "on") || !result.Applied || result.Component != "wxbridge" {
			t.Fatal(result)
		}
		manager, err := LoadNativeState(offlineTestGet(t, root, testStatePath))
		if err != nil {
			t.Fatal(err)
		}
		control := map[string][]byte{}
		for _, name := range []string{"contacts.json", "target-home", "mode.json"} {
			control[name] = offlineTestGet(t, root, testCommPath+name)
		}
		flag := filepath.Join(root, testCommPath, "off")
		if option == "off" {
			control["off"] = offlineTestGet(t, root, testCommPath+"off")
		} else if _, err := os.Stat(flag); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("stale off flag")
		}
		if got, seq, e := manager.CheckNativeControl("ws02", control); e != nil || got != "manual" || seq != 1700000000123 {
			t.Fatal("controller import failed", got, seq, e)
		}
		route, err := manager.Resolve("ws02", "甲", "")
		if result.On && (err != nil || route.WorkID != "ws07" || route.Agent != "codex") || !result.On && err == nil {
			t.Fatal("wrong route after reload", err)
		}
	}
}

func TestOfflineRootControlFailureCanBeRetried(t *testing.T) {
	root := newOfflineTest(t)
	blocker := filepath.Join(root, testCommPath, "contacts.json")
	if err := os.MkdirAll(blocker, 0700); err != nil {
		t.Fatal(err)
	}
	const body = `{"contacts":[{"name":"新主控"}]}`
	offlineTestRun(t, root, body, 6, "set-contacts", "ws02")
	offlineTestRun(t, root, "", 6, "set-component", "ws02", "wxbridge", "off")
	m, err := LoadNativeState(offlineTestGet(t, root, testStatePath))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := m.Get("ws02")
	if c.Contact != "新主控" || c.Components["wxbridge"] {
		t.Fatal("saved selection lost")
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	offlineTestRun(t, root, body, 0, "set-contacts", "ws02")
	if got := string(offlineTestGet(t, root, testCommPath+"contacts.json")); got != `{"contacts": [{"name": "新主控", "agent": "claude"}]}`+"\n" {
		t.Fatal(got)
	}
	if len(offlineTestGet(t, root, testCommPath+"off")) != 0 {
		t.Fatal("wrong off flag")
	}
}

func TestOfflineRootFeatureSelectionAndBadBodies(t *testing.T) {
	root := newOfflineTest(t)
	state := offlineTestGet(t, root, testStatePath)
	offlineTestPut(t, root, testLimits, []byte("COMM=private\n"))
	const privateOnly = `{"contacts":[{"name":"新主控"}]}`
	offlineTestRun(t, root, privateOnly, 3, "set-contacts", "ws02")
	offlineTestRun(t, root, privateOnly, 3, "set-contacts", "ws07")
	offlineTestRun(t, root, privateOnly, 7, "set-contacts", "ws01")
	for _, body := range []string{"", "[]", privateOnly + "{}", privateOnly + strings.Repeat(" ", 16384),
		`{"contacts":[{"name":"甲","name":"乙"}]}`, `{"contacts":[{"name":"\ud800"}]}`,
		`{"contacts":[{"name":"空格 "}]}`, `{"contacts":[{"name":"a"}],"groups":null}`} {
		offlineTestRun(t, root, body, 2, "set-contacts", "ws02")
	}
	if !bytes.Equal(state, offlineTestGet(t, root, testStatePath)) {
		t.Fatal("invalid request changed inventory")
	}
	const kept = `{"contacts":[{"name":"新主控"}],"groups":[{"name":"项目组","self":"助手","members":["甲"],"agent":"codex"}]}`
	offlineTestRun(t, root, kept, 0, "set-contacts", "ws02")
	roster := string(offlineTestGet(t, root, testCommPath+"contacts.json"))
	if strings.Contains(roster, "项目组") || !strings.Contains(roster, `"group": false`) ||
		!bytes.Contains(offlineTestGet(t, root, testStatePath), []byte("项目组")) {
		t.Fatal("hidden list changed or exposed", roster)
	}
	offlineTestPut(t, root, testLimits, []byte("COMM=private\nCOMM=group\n"))
	offlineTestRun(t, root, kept, 3, "set-contacts", "ws02")
}

func TestOfflineRootStatusIsReadOnlyAndFiltered(t *testing.T) {
	root := newOfflineTest(t)
	check := func() BridgeStatus {
		return offlineTestRun(t, root, "", 0, "wxbridge-status", "ws02").(BridgeStatus)
	}
	if got := check(); got.State != "absent" {
		t.Fatal(got)
	}
	offlineTestPut(t, root, "home/ws02/.wxbridge/status.json", []byte(`{"state":"off"}`))
	path := "home/comm_user/.wxbridge/status.json"
	offlineTestPut(t, root, path, []byte(`{"state":"running","updatedAt":1699999993,"manual":false,"message":"NEVER_OUTPUT"}`))
	got := check()
	encoded, _ := json.Marshal(got)
	if got.ID != "ws02" || got.State != "running" || got.Age == nil || *got.Age != 7 ||
		got.Manual == nil || *got.Manual || bytes.Contains(encoded, []byte("NEVER_OUTPUT")) {
		t.Fatal(got)
	}
	offlineTestPut(t, root, path, make([]byte, BridgeStatusLimit+1))
	if got := check(); got.State != "unknown" {
		t.Fatal(got)
	}
	offlineTestRun(t, root, "", 3, "wxbridge-status", "ws07")
	offlineTestRun(t, root, "", 7, "wxbridge-status", "ws01")
}
