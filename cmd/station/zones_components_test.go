package main

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"wscompute/workspace"
)

func TestComponentReceiptsAcrossRestart(t *testing.T) {
	f := collectionStart(t, false)
	for _, tc := range []struct{ id, name, fail string }{
		{"ws01", "files", "start:files"}, {"ws02", "desktop", "start:desktop"}, {"ws02", "wxbridge", "sync-control"},
	} {
		call := func(opt, payload string) row {
			return f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"set-component", tc.id, tc.name, opt}, Payload: []byte(payload)}}, "admin")
		}
		if r := call("off", ""); r["ok"] != true || r["trace"] != nil {
			t.Fatal(r)
		}
		n := len(f.z.history.Events)
		if r := call("on", `{"fail":"never"}`); r["ok"] != false || r["code"] != 2 || len(f.z.history.Events) != n {
			t.Fatal(r)
		}
		r := call("on", `{"fail":"`+tc.fail+`"}`)
		if r["code"] != 6 || r["changed"] != true || len(f.z.history.Events) != n+1 {
			t.Fatal(r)
		}
		f.restart()
		if _, err := f.z.hostFiles(false); err == nil {
			t.Fatal("plain directory lost pending operation")
		}
		f = hostCycle(t, f, true)
		w, _ := f.z.manager.Get(tc.id)
		files := tc.name == "files"
		if !w.Components[tc.name] || f.z.ingressReady() != files || (f.z.manager.AuthorizeFiles("ws02", "ws01") == nil) == files {
			t.Fatal(tc, w)
		}
		if r := call("on", "{}"); r["ok"] != true || r["trace"] == nil {
			t.Fatal(r)
		}
		f.restart()
		if !f.z.ingressReady() || f.z.manager.AuthorizeFiles("ws02", "ws01") != nil || f.z.manager.HasPendingComponents() {
			t.Fatal(tc)
		}
	}
}

func TestComponentHostFeaturesReadOnly(t *testing.T) {
	f := collectionStart(t, true)
	before := f.z.manager.NativeLimits()
	q := zoneInput{Op: "host-features", Params: []string{"COMM=off\nCOMPUTE=task,script,native\nCOMPUTE_STATIONS=2"}}
	r := f.send(q, q.Op)
	if v := r["data"].(workspace.HostFeatures); v.Comm.Comm || !v.Compute.Enabled || len(v.Compute.Tiers) != 3 || v.MaxStations != 2 {
		t.Fatal(r)
	}
	for _, params := range [][]string{{"", ""}, {"x\x00"}, {strings.Repeat("A", 4097)}} {
		f.reject(zoneInput{Op: q.Op, Params: params})
	}
	q.Mode = "auto"
	f.reject(q)
	defaults := f.send(zoneInput{Op: q.Op}, q.Op)
	if !reflect.DeepEqual(defaults["data"], workspace.ParseHostFeatures(string(before))) || len(f.z.history.Events) != 0 || !bytes.Equal(f.z.manager.NativeLimits(), before) {
		t.Fatal(defaults)
	}
}

func TestComponentLegacyThenCurrent(t *testing.T) {
	f := collectionStart(t, false)
	f.z.legacyComponents = true
	r := modeAdmin(f, "set-component", "ws02", "desktop", "off")
	if _, ok := r["data"].(workspace.Record); !ok {
		t.Fatal(r)
	}
	f.z.history.Events[0].Revision = 15
	f.restart()
	f.panel("POST", "/ws02/components", `{"component":"rdp","on":true}`, 409)
	r = modeAdmin(f, "set-component", "ws02", "desktop", "on")
	if r["data"].(row)["applied"] != true {
		t.Fatal(r)
	}
	modeRequest(f, "ws02", "manual")
	f.restart()
	f.z.history.Events[2].Revision = 15
	if _, e := restoreZones(t.Context(), f.send(zoneInput{Op: "checkpoint"}, "checkpoint")["snapshot"].([]byte)); e == nil {
		t.Fatal("accepted revision downgrade")
	}
}
