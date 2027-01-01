package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// All inputs are local fixtures. Even the unavailable socket is an injected
// dial failure, so this test cannot accidentally contact a running gateway.
func TestPCStatusDirectory(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("PC_STATION", "")
	t.Setenv("COMPUTE_GATE_SOCKET", "")
	root := t.TempDir()
	file := filepath.Join(root, "file")
	if e := os.WriteFile(file, []byte("record"), 0600); e != nil {
		t.Fatal(e)
	}
	const offline = "本地算力站不在线（电脑没开机、没联网，或还没配对）"
	for _, tc := range []struct {
		name, path, want string
		dials            int
	}{
		{"no-parent", filepath.Join(root, "none", "gate.sock"), noLocalCompute, 0},
		{"parent-file", filepath.Join(file, "gate.sock"), noLocalCompute, 0},
		{"empty-directory", filepath.Join(root, "gate.sock"), offline, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PC_SOCKET", tc.path)
			for _, asJSON := range []bool{false, true} {
				calls := 0
				args := []string{"status"}
				if asJSON {
					args = append(args, "--json")
				}
				dial := func(path string) (*client, error) {
					if path != tc.path {
						t.Errorf("changed socket %s", path)
					}
					calls++
					return nil, &net.OpError{Op: "dial", Net: "unix", Err: os.ErrNotExist}
				}
				text, err := capturePCStdout(t, func() error {
					return runWithServices(args, dial, dial, loadStationCatalog, currentVMConnectDeps, statusDirectoryPresent)
				})
				if pcExitCode(err) != 3 || calls != tc.dials {
					t.Fatal(err, calls)
				}
				if asJSON {
					var msg map[string]any
					if json.Unmarshal([]byte(text), &msg) != nil || len(msg) != 2 || msg["online"] != false || msg["reason"] != tc.want {
						t.Fatal("JSON", text)
					}
				} else if text != tc.want+"\n" {
					t.Fatal("message", text)
				}
			}
			if tc.dials == 0 {
				text, e := capturePCStdout(t, func() error { return run([]string{"status"}) })
				if pcExitCode(e) != 3 || text != noLocalCompute+"\n" {
					t.Fatal("entry point", e, text)
				}
			}
		})
	}
	if _, e := os.Lstat(filepath.Join(root, "none")); !os.IsNotExist(e) {
		t.Fatal("status created a directory", e)
	}
}

func TestPCStatusCheckOrder(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("PC_SOCKET", "")
	t.Setenv("COMPUTE_GATE_SOCKET", "")
	t.Setenv("PC_STATION", "")
	catalog := func(string) *stationCatalog {
		return parseStationCatalog([]byte(`{"v":1,"mode":"multi","max":3,"stations":[{"slot":1,"label":"一","expires":null,"expired":false},{"slot":2,"label":"二","expires":"2025-01-01T00:00:00Z","expired":true}]}`))
	}
	if p := catalog(""); p == nil || p.paired != 2 {
		t.Fatal("catalog")
	}
	for _, tc := range []struct {
		name                string
		args                []string
		exists              bool
		code, probes, dials int
		text                string
	}{
		{"usage", []string{"status", "x"}, false, 2, 0, 0, ""},
		{"unpaired", []string{"--站", "3", "status"}, false, 1, 0, 0, ""},
		{"no-directory-first", []string{"--站", "2", "status"}, false, 3, 1, 0, noLocalCompute},
		{"expired-with-directory", []string{"--站", "2", "status"}, true, 3, 1, 1, "已到期"},
		{"multiple", []string{"status"}, true, 3, 1, 1, "主人断开了"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probes, dials := 0, 0
			probe := func(path string) bool {
				probes++
				if tc.name != "multiple" && path != "/run/compute/gate-2.sock" {
					t.Errorf("wrong route %s", path)
				}
				return tc.exists
			}
			dial := func(string) (*client, error) {
				dials++
				return nil, &net.OpError{Op: "dial", Net: "unix", Err: os.ErrNotExist}
			}
			text, err := capturePCStdout(t, func() error {
				return runWithServices(tc.args, dial, dial, catalog, currentVMConnectDeps, probe)
			})
			if pcExitCode(err) != tc.code || probes != tc.probes || dials != tc.dials ||
				!strings.Contains(text, tc.text) || tc.text == "" && text != "" {
				t.Fatal(err, pcExitCode(err), text, probes, dials)
			}
		})
	}
}
