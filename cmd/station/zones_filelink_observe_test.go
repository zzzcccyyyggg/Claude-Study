package main

import (
	"testing"
	"wscompute/workspace"
)

func observedFileEvent(f *collectionFlow, op, raw string) row {
	f.t.Helper()
	q := zoneFileLinkInput(op)
	q.Admin.Payload = []byte(raw)
	return f.send(q, "admin")
}

func TestFileLinkReplacementReplay(t *testing.T) {
	f := collectionStart(t, false)
	r := observedFileEvent(f, "key", `{"observe":true,"fault":"delivery"}`)
	if r["ok"] != false || r["changed"] != true || r["code"] != 6 || r["message"] != "钥匙没有交给通讯区" {
		t.Fatal(r)
	}
	f.restart()
	c, _ := f.z.manager.Get("ws02")
	if !c.Xfer.Keyed || f.send(zoneInput{Op: "status"}, "status")["files"] != false || f.z.manager.StoredFileGrant("ws02", "ws01") {
		t.Fatal(c)
	}
	r = observedFileEvent(f, "add", `{"observe":true}`)
	if r["data"].(map[string]any)["keyed"] != true || f.z.manager.AuthorizeFiles("ws02", "ws01") == nil {
		t.Fatal(r)
	}
	f.restart()
	checkZoneFileLink(f, "key", true, true)
	f.restart()
	if f.z.manager.AuthorizeFiles("ws02", "ws01") != nil {
		t.Fatal("legacy retry lost")
	}
}

func TestFileLinkCleanupReplay(t *testing.T) {
	f := collectionStart(t, false)
	r := observedFileEvent(f, "remove", `{"observe":true,"fault":"cleanup"}`)
	if r["changed"] != true || r["ok"] != false || r["reassert"] != nil {
		t.Fatal(r)
	}
	f.restart()
	if f.z.manager.AuthorizeFiles("ws02", "ws01") == nil || f.z.manager.Authorize("ws02", "ws01") != nil {
		t.Fatal("wrong channel revoked")
	}
	r = observedFileEvent(f, "remove", `{"observe":true}`)
	if r["data"].(map[string]any)["keyRemoved"] != 1 || r["reassert"] != true {
		t.Fatal(r)
	}
	f.restart()
	r = observedFileEvent(f, "remove", `{"observe":true}`)
	if r["data"].(map[string]any)["keyRemoved"] != 0 {
		t.Fatal(r)
	}
}

func TestFileLinkInventoryPoll(t *testing.T) {
	f := collectionStart(t, false)
	for _, raw := range []string{`{"linkInventory":null}`, `{"LinkInventory":{}}`, `{"linkInventory":{"current":null}}`, `{"linkInventory":{},"links":{}}`, `{"linkInventory":{},"Links":{}}`, `{"linkInventory":{"missingTable":true,"missingTable":true}}`} {
		if r := f.send(pollCommand(raw), "admin"); r["ok"] != false || r["code"] != 2 {
			t.Fatal(raw, r)
		}
	}
	for _, raw := range []string{`{"linkInventory":{}}`, `{"linkInventory":{"current":[]}}`, `{"computeSeen":[],"linkInventory":{}}`} {
		r := f.send(pollCommand(raw), "admin")
		v, ok := r["data"].(workspace.FWCompatReport)
		if !ok || v.OrcaLink == nil || !v.OrcaLink.OK || v.OrcaLink.Wanted != 6 || v.OrcaLink.Added != 6 || v.OrcaLink.Removed != 0 {
			t.Fatal(raw, r)
		}
	}
	if len(f.z.history.Events) != 0 {
		t.Fatal("inspection changed the journal")
	}
	r := f.send(pollCommand(`{"linkInventory":{"missingTable":true},"computeSeen":[{"id":"ws01","slot":1,"body":{"online":true}}]}`), "admin")
	v, ok := r["data"].(workspace.FWCompatReport)
	if !ok || v.OrcaLink == nil || v.OrcaLink.OK || *v.OrcaLink.Table || len(f.z.history.Events) != 1 {
		t.Fatal(r)
	}
	f.restart()
	if len(f.z.stationSeen("ws01", 1)) == 0 {
		t.Fatal("telemetry lost during inventory replay")
	}
}

func TestFileLinkMixedCleanupReplay(t *testing.T) {
	for _, fault := range []string{"cleanup", "reconcile"} {
		t.Run(fault, func(t *testing.T) {
			f := collectionStart(t, false)
			r := observedFileEvent(f, "remove", `{"observe":true,"fault":"cleanup"}`)
			if r["changed"] != true {
				t.Fatal(r)
			}
			r = observedFileEvent(f, "remove", `{"fault":"`+fault+`"}`)
			if r["ok"] != false || r["changed"] != true {
				t.Fatal(r)
			}
			r = observedFileEvent(f, "remove", `{"observe":true}`)
			if r["data"].(map[string]any)["keyRemoved"] != 0 {
				t.Fatal(r)
			}
			f.restart()
			if f.z.manager.AuthorizeFiles("ws02", "ws01") == nil {
				t.Fatal("mixed journal revived grant")
			}
			info, e := f.z.manager.FilesInfo("ws01")
			if e != nil || len(info.Files.Keys) != 0 {
				t.Fatal(info, e)
			}
		})
	}
}

func TestFileLinkShortcutAtomicReplay(t *testing.T) {
	for _, mode := range []string{"ready", "unlinked", "leftover"} {
		t.Run(mode, func(t *testing.T) {
			f := collectionStart(t, false)
			if mode == "unlinked" {
				f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
			}
			if mode == "leftover" {
				observedFileEvent(f, "remove", `{"observe":true,"fault":"cleanup"}`)
			}
			f.send(zoneInput{Op: "zone-stop", Zone: "work"}, "zone-stopped")
			events := len(f.z.history.Events)
			f.reject(zoneInput{Op: "file-link"})
			if len(f.z.history.Events) != events {
				t.Fatal("wrote rejected operation")
			}
			f.send(zoneInput{Op: "zone-start", Zone: "work"}, "zone-started")
			if (f.z.manager.AuthorizeFiles("ws02", "ws01") == nil) != (mode == "ready") {
				t.Fatal("stopped grant changed")
			}
			f.restart()
			r := observedFileEvent(f, "remove", `{"observe":true}`)
			if (r["data"].(map[string]any)["keyRemoved"] == 1) != (mode != "unlinked") {
				t.Fatal(r)
			}
			f.restart()
		})
	}
}
