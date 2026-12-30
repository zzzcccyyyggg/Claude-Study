package main

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"wscompute/workspace"
)

// Exercise the dispatcher with argument vectors. Count a verb only after its
// implementation has produced a successful, non-empty management response.
// The preconfigured pair is kept separate from the disposable third unit.
func TestZonesCommandCoverage(t *testing.T) {
	z, err := newZones()
	if err != nil {
		t.Fatal(err)
	}
	defer z.close()
	seen := map[string]int{}
	call := func(body string, argv ...string) any {
		t.Helper()
		r := z.admin(&adminInput{Argv: argv, Payload: json.RawMessage(body)})
		if r["action"] != "admin" || r["ok"] != true || r["data"] == nil {
			t.Fatalf("%q returned %#v", argv, r)
		}
		seen[argv[0]]++
		return r["data"]
	}
	for _, name := range []string{"host-status", "fw-compat", "files-list", "port-group", "open-ports-list"} {
		call("", name)
	}
	call("{}", "host-packages")
	call("{}", "comm-packages")
	call("", "host-clean", "scan")
	call("", "orca-runtime", "status")
	if got := call("", "mihomo", "list").(row); len(got["sources"].([]row)) != 0 {
		t.Fatal(got)
	}

	// Isolated record lifecycle, including changes restricted to stopped units.
	alloc := call(`{"role":"work"}`, "allocate").(workspace.Record)
	id := alloc.ID
	if id != "ws03" || alloc.State != "allocating" {
		t.Fatal(alloc)
	}
	call("", "provision", id)
	call("", "setup", id)
	call(`{"cpus":2,"memoryMB":4096}`, "set-resources", id)
	call(`{"timezone":"Asia/Shanghai","locale":"zh_CN.UTF-8","screen":"1440x900"}`, "set-identity", id)
	call("", "clear-identity", id)
	call(`{"ports":[8123]}`, "set-open-ports", id)
	call("", "set-port", id, "6773")
	call(`{"mode":"blocked"}`, "set-egress", id)
	call("", "test-egress", id)
	call(`{"direct":true}`, "clear-egress", id)
	if got := call("", "status", id).(workspace.Record); got.Port != 6773 || got.State != "stopped" || got.CPUs != 2 || got.MemoryMB != 4096 {
		t.Fatal(got)
	}
	call("", "start", id)
	call("", "link", id)
	call("", "pair-offer", id)
	call("", "rdp-password", id)
	call("", "agent", id, "check", "all")
	call("", "repair-agents", id)
	call("", "stop", id)
	if got := call("", "destroy", id, "--delete-home").(row); got["state"] != "destroyed" {
		t.Fatal(got)
	}

	// Fixtures use integer labels only. No real keys or account data are read.
	call(`{"fixture":2}`, "set-sshkey", "ws01")
	call("", "files-info", "ws01")
	call(`{"fixture":2}`, "clear-sshkey", "ws01")
	call("", "compute", "status", "ws01")
	call("", "orcalink", "remove", "ws02")
	call("", "orcalink", "add", "ws02")
	call("", "orcalink", "pair", "ws02")
	call("", "filelink", "remove", "ws02")
	call("", "filelink", "add", "ws02")
	call("", "filelink", "key", "ws02")
	call("", "set-component", "ws02", "desktop", "off")
	call("", "set-component", "ws02", "desktop", "on")
	call(`{"contacts":[{"name":"主控"}]}`, "set-contacts", "ws02")
	call("", "wxbridge-mode", "ws02", "manual")
	if z.pollControlMode("") != "applied" {
		t.Fatal("mode request not consumed")
	}
	if got := call("", "wxbridge-status", "ws02").(row); got["mode"] != "manual" || !z.ingressReady() || z.manager.AuthorizeFiles("ws02", "ws01") != nil {
		t.Fatal(got)
	}

	names := slices.Sorted(maps.Keys(seen))
	if len(names) != 40 {
		t.Fatalf("expected 40 distinct commands, got %d: %v", len(names), names)
	}
	t.Logf("%d distinct successful commands: %s", len(names), strings.Join(names, ", "))
}
