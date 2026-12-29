package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"wscompute/workspace"
)

// Only synthetic catalog labels and positions reach the same replayable
// management entry points used by the offline station.
type catalogFlow struct{ *collectionFlow }

func (f catalogFlow) request(action string, body row, status int) row {
	f.t.Helper()
	api := &panelRequest{Method: "GET", Path: "/api/mihomo"}
	if action != "" {
		api.Method = "POST"
		api.Path += "/" + action
		raw, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		api.Body = raw
	}
	v := f.send(zoneInput{Op: "panel-api", API: api}, "panel-api")
	if v["status"] != status || v["ok"] != (status == 200) {
		f.t.Fatalf("%s expected %d, got %v", action, status, v)
	}
	if status != 200 {
		if v["completed"] != 0 {
			f.t.Fatal(v)
		}
		return v
	}
	if v["completed"] != 1 {
		f.t.Fatal(v)
	}
	return v["data"].(row)
}
func (f catalogFlow) list() row {
	f.t.Helper()
	n := len(f.z.history.Events)
	v := f.request("", nil, 200)
	if n != len(f.z.history.Events) {
		f.t.Fatal("catalog read recorded as a mutation")
	}
	return v
}
func (f catalogFlow) preview(op string, payload row) string {
	f.t.Helper()
	rev := f.z.catalog.Revision()
	raw := maps.Clone(payload)
	raw["dryRun"] = true
	result := f.request(op, raw, 200)
	check, ok := result["check"].(string)
	if !ok || len(check) != 64 || strings.Trim(check, "0123456789abcdef") != "" || rev != f.z.catalog.Revision() {
		f.t.Fatal(result)
	}
	return check
}
func (f catalogFlow) commit(op string, payload row) row {
	f.t.Helper()
	raw := maps.Clone(payload)
	raw["check"] = f.preview(op, payload)
	return f.request(op, raw, 200)
}
func (f catalogFlow) restoreCatalog() {
	f.t.Helper()
	before := f.list()
	rev := f.z.catalog.Revision()
	f.restart()
	if after := f.list(); !reflect.DeepEqual(before, after) || f.z.catalog.Revision() != rev {
		f.t.Fatalf("catalog changed after restart\nbefore %v\nafter %v", before, after)
	}
}
func (f catalogFlow) binding(id, mode, name, reason string) {
	f.t.Helper()
	e, ok := f.detail(id)["egress"].(workspace.EgressStatus)
	if !ok || !e.Configured || e.Mihomo == nil || e.Mode != mode {
		f.t.Fatalf("%s mode=%s, got %+v", id, mode, e)
	}
	actual := ""
	if p := e.Mihomo.Reason; p != nil {
		actual = *p
	}
	if actual != reason {
		f.t.Fatalf("%s reason=%s, got %s", id, reason, actual)
	}
	want := &workspace.CatalogRef{Source: "s1", Name: name}
	if name == "" {
		want = nil
	}
	if !reflect.DeepEqual(e.Mihomo.Effective, want) {
		f.t.Fatalf("%s effective=%v, got %v", id, want, e.Mihomo.Effective)
	}
}
func (f catalogFlow) adminCatalog(op, id, body string, code int) row {
	f.t.Helper()
	argv := []string{"mihomo", op}
	if id != "" {
		argv = append(argv, id)
	}
	v := f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: argv, Payload: json.RawMessage(body)}}, "admin")
	if v["ok"] != (code == 0) || code != 0 && v["code"] != code {
		f.t.Fatalf("%v expected %d, got %v", argv, code, v)
	}
	if code != 0 {
		return v
	}
	return v["data"].(row)
}

func TestZonesCatalogPreviewBindingsAndReuse(t *testing.T) {
	f := catalogFlow{collectionStart(t, true)}
	if got := f.list(); len(got["sources"].([]row)) != 0 || got["default"] != nil {
		t.Fatal(got)
	}
	f.create(`{"name":"演示甲"}`, "ws01")
	f.create(`{"name":"演示乙"}`, "ws02")
	add := row{"kind": "manual", "name": "甲"}
	f.request("add", add, 400)
	f.request("add", row{"kind": "manual", "name": "甲", "check": "bad"}, 400)
	f.request("add", row{"kind": "manual", "name": "甲", "dryRun": true, "extra": 1}, 400)
	f.request("add", row{"kind": "manual", "name": "192.0.2.1", "dryRun": true}, 400)
	check := f.preview("add", add)
	f.request("add", row{"kind": "manual", "name": "乙", "check": check}, 409)
	if f.z.catalog.Revision() != 0 {
		t.Fatal("failed preview mutated catalog")
	}
	f.restoreCatalog()
	add["check"] = check
	if v := f.request("add", add, 200); v["source"].(row)["id"] != "s1" {
		t.Fatal(v)
	}
	f.request("add", add, 409)
	f.request("remove", row{"id": "s9", "dryRun": true}, 404)
	pick := row{"source": "s1", "name": "甲"}
	stale := f.preview("default", pick)
	f.panel("POST", "/ws01/egress", `{"mode":"follow"}`, 409)
	for _, id := range []string{"ws01", "ws02"} {
		f.panel("POST", "/"+id+"/stop", "", 200)
	}
	f.panel("POST", "/ws01/egress", `{"mode":"follow"}`, 200)
	f.panel("POST", "/ws02/egress", `{"mode":"pinned","source":"s1","name":"甲"}`, 200)
	f.binding("ws01", "follow", "", "no-default")
	f.binding("ws02", "pinned", "甲", "")
	f.request("default", row{"source": "s1", "name": "甲", "check": stale}, 409)
	preview := f.commit("default", pick)
	if len(preview["followers"].([]row)) != 1 || len(preview["pinned"].([]row)) != 1 {
		t.Fatal(preview)
	}
	f.binding("ws01", "follow", "甲", "")
	f.restoreCatalog()
	old := f.preview("remove", row{"id": "s1", "block": true})
	rename := f.commit("update", row{"id": "s1", "name": "乙"})
	if !slices.Equal(rename["affected"].([]string), []string{"ws01", "ws02"}) {
		t.Fatal(rename)
	}
	f.request("remove", row{"id": "s1", "block": true, "check": old}, 409)
	f.binding("ws01", "follow", "乙", "")
	f.binding("ws02", "pinned", "乙", "")
	inUse := f.commit("remove", row{"id": "s1"})
	if inUse["removed"] != false || !slices.Equal(inUse["refs"].([]string), []string{"default", "ws02"}) {
		t.Fatal(inUse)
	}
	f.panel("POST", "/ws02/destroy", `{"name":"演示乙","deleteHome":true}`, 200)
	f.create(`{"name":"复用乙"}`, "ws02")
	fresh := f.detail("ws02")
	if fresh["egress"] != nil || f.z.catalog.Reference("ws02", f.z.now.Unix()).Mode != "" {
		t.Fatal("reused workspace inherited old binding", fresh)
	}
	f.restoreCatalog()
	if f.detail("ws02")["egress"] != nil {
		t.Fatal("restored old binding")
	}
	removed := f.commit("remove", row{"id": "s1", "block": true})
	if removed["removed"] != true || !slices.Equal(removed["refs"].([]string), []string{"default"}) || !slices.Equal(removed["affected"].([]string), []string{"ws01"}) {
		t.Fatal(removed)
	}
	f.binding("ws01", "follow", "", "no-default")
	f.restoreCatalog()
	next := f.commit("add", row{"kind": "manual", "name": "乙"})
	if next["source"].(row)["id"] != "s2" || f.list()["defaultWasSet"] != true {
		t.Fatal(next)
	}
}

func TestZonesCatalogRefreshObservationsAndRecovery(t *testing.T) {
	f := catalogFlow{collectionStart(t, false)}
	nodes := []row{{"name": "甲", "version": 1}}
	f.commit("add", row{"kind": "subscription", "name": "演示", "nodes": nodes, "interval": 1})
	f.panel("POST", "/ws01/stop", "", 200)
	f.panel("POST", "/ws01/egress", `{"mode":"pinned","source":"s1","name":"甲"}`, 200)
	f.panel("POST", "/ws01/start", "", 200)
	f.binding("ws01", "pinned", "甲", "")
	n := len(f.z.history.Events)
	if r := f.request("test", row{"source": "s1", "name": "甲", "delay": 8}, 200); r["ok"] != true || r["delay"] != 8 {
		t.Fatal(r)
	}
	if r := f.request("test", row{"source": "s1", "name": "甲", "delay": 12001}, 200); r["ok"] != false || r["error"] != "connect" {
		t.Fatal(r)
	}
	f.request("test", row{"source": "s9", "name": "甲", "delay": 5}, 404)
	f.adminCatalog("verify", "ws01", `{"verified":true}`, 0)
	f.adminCatalog("ready", "ws01", `{"ready":true}`, 0)
	f.adminCatalog("ready", "ws01", `{}`, 5)
	f.adminCatalog("ready", "ws01", `{"id":"ws02","ready":true}`, 2)
	if len(f.z.history.Events) != n {
		t.Fatal("read-only observations were recorded")
	}
	f.send(zoneInput{Op: "advance", Seconds: 3600}, "flushed")
	if v := f.adminCatalog("reconcile", "", "", 0); v["due"] != "s1" {
		t.Fatal(v)
	}
	refresh := f.adminCatalog("reconcile", "", `{"id":"s1","error":"timeout"}`, 0)
	if refresh["refreshed"].(row)["ok"] != false {
		t.Fatal(refresh)
	}
	f.binding("ws01", "pinned", "甲", "")
	f.restoreCatalog()
	sub := f.list()["sources"].([]row)[0]["subscription"].(row)
	if sub["lastError"] != "timeout" || sub["lastOk"] == sub["lastTry"] {
		t.Fatal(sub)
	}
	revoked := f.request("refresh", row{"id": "s1", "error": "revoked", "dryRun": true}, 200)
	if revoked["ok"] != false || revoked["error"] != "revoked" {
		t.Fatal(revoked)
	}
	f.binding("ws01", "pinned", "", "revoked")
	f.request("test", row{"source": "s1", "name": "甲", "delay": 10}, 409)
	f.restoreCatalog()
	f.binding("ws01", "pinned", "", "revoked")
	f.adminCatalog("verify", "ws01", `{"verified":true}`, 5)
	f.commit("refresh", row{"id": "s1", "nodes": nodes})
	f.binding("ws01", "pinned", "", "revoked")
	f.commit("update", row{"id": "s1", "nodes": nodes})
	f.binding("ws01", "pinned", "甲", "")
	f.commit("refresh", row{"id": "s1", "nodes": []row{{"name": "乙"}}})
	f.binding("ws01", "blocked", "", "disabled")
	f.restoreCatalog()
	f.binding("ws01", "blocked", "", "disabled")
}

// Open a fresh store instance for each request, including between a preview
// and its commit. No API may import a caller-supplied snapshot in this mode.
func TestZonesCatalogStoredPreviewAndStaleRemoval(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "catalog")
	op := func(path string, body row, status int) row {
		t.Helper()
		api := &panelRequest{Path: "/api/" + path, Method: "GET"}
		if body != nil {
			api.Method = "POST"
			raw, e := json.Marshal(body)
			if e != nil {
				t.Fatal(e)
			}
			api.Body = raw
		}
		event, e := json.Marshal(zoneInput{Op: "panel-api", API: api})
		if e != nil {
			t.Fatal(e)
		}
		var dst bytes.Buffer
		if e = runStored(t.Context(), bytes.NewReader(event), &dst, dir); e != nil {
			t.Fatal(e)
		}
		var reply row
		if json.Unmarshal(dst.Bytes(), &reply) != nil || reply["status"] != float64(status) {
			t.Fatalf("%s returned %v", path, reply)
		}
		if status == 200 {
			return reply["data"].(row)
		}
		return reply
	}
	add := row{"kind": "file", "name": "合成目录", "nodes": []row{{"name": "甲"}, {"name": "乙"}}, "groups": []row{{"name": "组合", "members": []string{"甲", "乙"}}}}
	dry := maps.Clone(add)
	dry["dryRun"] = true
	v := op("mihomo/add", dry, 200)
	if len(op("mihomo", nil, 200)["sources"].([]any)) != 0 {
		t.Fatal("preview created source")
	}
	add["check"] = v["check"]
	op("mihomo/add", add, 200)
	before := op("mihomo/remove", row{"id": "s1", "dryRun": true, "block": true}, 200)
	op("workspaces/ws01/stop", row{}, 200)
	op("workspaces/ws01/egress", row{"mode": "pinned", "source": "s1", "name": "组合"}, 200)
	expected := op("mihomo", nil, 200)
	op("mihomo/remove", row{"id": "s1", "check": before["check"], "block": true}, 409)
	op("mihomo/update", row{"id": "s1", "dryRun": true, "nodes": []row{{"name": "甲", "unknown": 1}}}, 400)
	if r := op("mihomo", nil, 200); !reflect.DeepEqual(r, expected) {
		t.Fatal("rejected requests changed durable state")
	}
	after := op("mihomo/remove", row{"id": "s1", "dryRun": true, "block": true}, 200)
	if after["check"] == before["check"] || !reflect.DeepEqual(after["refs"], []any{"ws01"}) {
		t.Fatal(after)
	}
	op("mihomo/remove", row{"id": "s1", "check": after["check"], "block": true}, 200)
	detail := op("workspaces/ws01", nil, 200)["egress"].(row)
	if detail["mode"] != "blocked" || detail["pick"] != nil || detail["mihomo"].(row)["reason"] != "disabled" {
		t.Fatal(detail)
	}
	if got := op("mihomo", nil, 200); len(got["sources"].([]any)) != 0 {
		t.Fatal(got)
	}
}
