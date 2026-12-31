package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"wscompute/internal/hostinstall"
	"wscompute/wxbridge"
)

func TestHostInstallPlan(t *testing.T) {
	f := collectionStart(t, true)
	f.create(`{"name":"工作甲","user":"alpha"}`, "ws01")
	f.create(`{"name":"通信甲","user":"chat_a","role":"comm","target":"ws01"}`, "ws02")
	f.send(assistMessage("install", "do-not-print-body"), "forward")
	tree, err := f.z.hostFiles(false)
	if err != nil {
		t.Fatal(err)
	}
	roles, _, err := syncHostRoles(tree)
	if err != nil {
		t.Fatal(err)
	}
	var first *hostinstall.Plan
	for _, source := range []wxbridge.BridgeTree{tree, roles} {
		src := filepath.Join(t.TempDir(), "source")
		if err = source.WriteHostNew(src); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err = installHost(t.Context(), "host-plan", src, "", &buf); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(buf.Bytes(), []byte("do-not-print-body")) {
			t.Fatal("message text in report")
		}
		plan := new(hostinstall.Plan)
		if err = json.Unmarshal(buf.Bytes(), plan); err != nil {
			t.Fatal(err)
		}
		if plan.Zones != 2 || len(plan.Source) != 64 || plan.Files+plan.Directories != len(plan.Entries) {
			t.Fatal("invalid counts")
		}
		found := map[string]bool{}
		units := 0
		for _, e := range plan.Entries {
			if strings.HasPrefix(e.Path, "study/") || e.Path == "study" {
				t.Fatal(e.Path)
			}
			if strings.HasPrefix(e.Path, hostUnits) && e.Kind == "file" {
				units++
			}
			found[e.Path] = true
		}
		if !found["home/alpha/data"] || !found["home/chat_a/.wxbridge"] || !found["etc/passwd"] ||
			!found["etc/group"] || units != 4 {
			t.Fatal("missing role, home or accounts")
		}
		if found["run/workspace-compute/ws01"] || len(plan.Identities) != 4 {
			t.Fatal("untouched workspace acquired a gateway")
		}
		if first != nil && !reflect.DeepEqual(first.Entries, plan.Entries) {
			t.Fatal("roles changed final layout")
		}
		first = plan
		after, err := wxbridge.ReadHostTree(src)
		if err != nil || !maps.EqualFunc(source, after, bytes.Equal) {
			t.Fatal("source changed", err)
		}
		for _, action := range []string{"host-install", "host-verify", "host-repair", "host-remove"} {
			if err = installHost(t.Context(), action, src, filepath.Join(src, "x"), &buf); err == nil {
				t.Fatalf("overlapping trees accepted by %s", action)
			}
		}
	}
}

func TestHostInstallRejectsHistoryAndTampering(t *testing.T) {
	f := collectionStart(t, false)
	for _, history := range []bool{true, false} {
		tree, err := f.z.hostFiles(history)
		if err != nil {
			t.Fatal(err)
		}
		if !history {
			tree[wxbridge.HostStateFile] = append(tree[wxbridge.HostStateFile], byte(' '))
		}
		src := filepath.Join(t.TempDir(), "source")
		if err = tree.WriteHostNew(src); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err = installHost(t.Context(), "host-plan", src, "", &buf); err == nil || buf.Len() != 0 {
			t.Fatal("untrusted plan accepted")
		}
	}
}
