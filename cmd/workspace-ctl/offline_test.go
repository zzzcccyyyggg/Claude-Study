package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"wscompute/workspace"
	"wscompute/wxbridge"
)

func offlineCLIRoot(t *testing.T) string {
	t.Helper()
	manager := workspace.New()
	w, err := manager.Create(workspace.CreateRequest{User: "lab_work"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = manager.Create(workspace.CreateRequest{Role: workspace.Comm, User: "lab_comm", Target: w.ID}); err != nil {
		t.Fatal(err)
	}
	state, err := manager.NativeState()
	if err != nil {
		t.Fatal(err)
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "inventory")
	tree := wxbridge.BridgeTree{wxbridge.HostStateFile: state, wxbridge.HostLimitsFile: manager.NativeLimits()}
	if err := tree.WriteHostNew(root); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestOfflineRootCLIRoundTrip(t *testing.T) {
	root := offlineCLIRoot(t)
	for _, tc := range []struct {
		args []string
		body string
	}{
		{[]string{"--", "set-contacts", "ws02"}, `{"contacts":[{"name":"示例","agent":"codex"}]}`},
		{[]string{"wxbridge-mode", "ws02", "manual"}, ""},
		{[]string{"set-component", "ws02", "wxbridge", "off"}, ""},
		{[]string{"compute", "stations", "ws01"}, `{"mode":"multi","labels":{"2":"预留"}}`},
		{[]string{"wxbridge-status", "ws02"}, ""},
	} {
		args := append([]string{"--offline-root", root}, tc.args...)
		var out bytes.Buffer
		if code := runWithInput(args, strings.NewReader(tc.body), &out); code != 0 {
			t.Fatalf("%v: %d %s", tc.args, code, out.String())
		}
		var reply struct {
			OK   bool `json:"ok"`
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if json.Unmarshal(out.Bytes(), &reply) != nil || !reply.OK || reply.Data.ID == "" ||
			bytes.Count(out.Bytes(), []byte("\n")) != 1 || bytes.Contains(out.Bytes(), []byte("inventory")) {
			t.Fatal("unexpected output", out.String())
		}
	}
	// Use the same directory reader, state, bridge and compute validators
	// as station -offline-host-import on the resulting unindexed directory.
	tree, err := wxbridge.ReadHostTree(root)
	if err != nil {
		t.Fatal(err)
	}
	m, err := workspace.LoadNativeState(tree[wxbridge.HostStateFile])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.LoadHostProfile(tree[wxbridge.HostLimitsFile]); err != nil {
		t.Fatal(err)
	}
	control := map[string][]byte{}
	for _, name := range []string{"off", "mode.json", "target-home", "contacts.json"} {
		control[name] = tree["etc/workspace-mgr/wxbridge/ws02/"+name]
	}
	mode, seq, err := m.CheckNativeControl("ws02", control)
	c, _ := m.Get("ws02")
	if err != nil || mode != "manual" || seq < 1 || c.Contact != "示例" || c.Components["wxbridge"] ||
		string(control["target-home"]) != "/home/lab_work\n" {
		t.Fatal(mode, seq, err, c)
	}
	registry := tree["var/lib/workspace-compute/ws01/stations.json"]
	if err := m.LoadNativeStations("ws01", map[string][]byte{"compute/registry.json": registry}); err != nil ||
		!bytes.Contains(registry, []byte("预留")) {
		t.Fatal("station metadata was not preserved", err)
	}
}

func TestOfflineRootCLIPrivateDiagnostics(t *testing.T) {
	root := offlineCLIRoot(t)
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"--offline-root"}, 2},
		{[]string{"--offline-root", root, "--"}, 2},
		{[]string{"--offline-root", root, "set-contacts", "ws02"}, 2},
		{[]string{"--offline-root", root, "compute", "stations", "ws02"}, 3},
		{[]string{"--offline-root", root, "wxbridge-status", "ws08"}, 7},
		{[]string{"--offline-root", root, "destroy", "ws01", "--delete-home"}, 2},
		{[]string{"--offline-root", root, "set-resources", "ws01"}, 2},
	} {
		var out bytes.Buffer
		code := runWithInput(tc.args, strings.NewReader(`{"hidden":"REQUEST_MARKER"}`), &out)
		var got Failure
		if code != tc.code || json.Unmarshal(out.Bytes(), &got) != nil || got.Code != code || got.OK || got.Message == "" || got.Action != "" ||
			bytes.Contains(out.Bytes(), []byte("REQUEST_MARKER")) || bytes.Contains(out.Bytes(), []byte("inventory")) {
			t.Fatal(tc.args, code, out.String())
		}
	}
}
