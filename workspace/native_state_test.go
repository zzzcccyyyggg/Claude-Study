package workspace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func nativeFixture() map[string]map[string]any {
	unit := func(port int) map[string]any {
		return map[string]any{"state": "running", "port": port, "createdAt": "2025-06-25T01:00:00Z", "updatedAt": "2025-06-25T12:30:40Z"}
	}
	c, w, b := unit(7769), unit(7774), unit(7775)
	c["role"], c["target"], c["contact"] = Comm, "ws07", "主控"
	c["contacts"] = []Contact{{Name: "主控", Agent: "claude"}, {Name: "小李", Agent: "codex", Model: "test", Effort: "high"}}
	c["groups"] = []Group{{Name: "项目组", Self: "助手", Members: []string{"甲"}, Agent: "codex"}}
	c["link"], c["xfer"] = Link{true, true}, Xfer{true, true}
	w["user"], w["cpus"], w["memoryMB"], w["setupVersion"] = "sample7", 3, 4096, 2
	w["components"] = map[string]bool{"desktop": false, "rdp": true, "files": true}
	w["setupMissing"] = []string{"deepseek", "codex"}
	w["openPorts"], w["openPortNames"] = []int{18765}, map[string]string{"18765": "测试"}
	w["identity"] = map[string]any{"timezone": "UTC", "locale": "C.UTF-8", "screen": "1600x900", "machineIdSet": true}
	w["home"], w["cidr"], w["id"] = "untrusted", "bogus", "ws02"
	b["state"] = "stopped"
	return map[string]map[string]any{"ws02": c, "ws07": w, "ws08": b}
}

func nativeInput(t *testing.T, rows map[string]map[string]any) []byte {
	t.Helper()
	raw, e := json.Marshal(map[string]any{"version": 1, "workspaces": rows})
	if e != nil {
		t.Fatal(e)
	}
	return raw
}

func restoredNative(t *testing.T, rows map[string]map[string]any) *Manager {
	t.Helper()
	m, e := LoadNativeState(nativeInput(t, rows))
	if e != nil {
		t.Fatal(e)
	}
	raw, e := m.NativeState()
	if e != nil {
		t.Fatal(e)
	}
	next, e := LoadNativeState(raw)
	if e != nil {
		t.Fatal(e)
	}
	back, e := next.NativeState()
	if e != nil || !bytes.Equal(raw, back) {
		t.Fatal("unstable public projection", e)
	}
	return next
}

func TestNativeStateSparse(t *testing.T) {
	m := restoredNative(t, nativeFixture())
	if m.PortGroup() != 1 || len(m.List()) != 3 {
		t.Fatal("sparse numbering")
	}
	w, ok := m.Get("ws07")
	if !ok || w.User != "sample7" || w.CPUs != 3 || w.MemoryMB != 4096 || w.Components["desktop"] || w.CIDR != "10.200.6.0/24" {
		t.Fatal(w)
	}
	if _, extra := w.Components["wxbridge"]; extra {
		t.Fatal("work got a bridge component")
	}
	b, _ := m.Get("ws08")
	if b.User != "ws08" || b.CPUs != 2 || b.MemoryMB != 3072 || b.State != "stopped" {
		t.Fatal(b)
	}
	v, e := m.SetupStatus("ws07")
	if e != nil || v.SetupVersion != 2 || !slices.Equal(v.SetupMissing, []string{"codex", "deepseek"}) {
		t.Fatal(v, e)
	}
	l, e := m.LocaleStatus("ws07")
	if e != nil || !l.Identity.Configured || l.Identity.Screen != "1600x900" {
		t.Fatal(l, e)
	}
	p, e := m.OpenPortStatus("ws07")
	if e != nil || len(p.OpenPorts) != 1 || p.OpenPortNames["18765"] != "测试" {
		t.Fatal(p, e)
	}
	raw, e := m.NativeState()
	if e != nil || !bytes.Contains(raw, []byte("/home/sample7")) || !bytes.Contains(raw, []byte("2025-06-25T12:30:40Z")) || bytes.Contains(raw, []byte("untrusted")) {
		t.Fatal("derived fields")
	}
	r, e := m.Create(CreateRequest{})
	if e != nil || r.ID != "ws01" || r.Port != 7768 {
		t.Fatal(r, e)
	}
	if e = m.UpdateCapacity(1, 1, 10000); e != nil {
		t.Fatal(e)
	}
	if e = m.Start("ws08"); e != ErrCapacity {
		t.Fatal("running occupancy lost", e)
	}
	if e = m.Stop("ws07"); e != nil || m.Authorize("ws02", "ws07") == nil || m.AuthorizeFiles("ws02", "ws07") == nil {
		t.Fatal("stopped target remained reachable", e)
	}
	if e = m.Start("ws08"); e != nil {
		t.Fatal(e)
	}
}

func TestNativeStateIndependentGrants(t *testing.T) {
	for _, link := range []Link{{}, {true, false}, {true, true}} {
		for _, xfer := range []Xfer{{}, {true, false}, {true, true}} {
			rows := nativeFixture()
			rows["ws02"]["link"], rows["ws02"]["xfer"] = link, xfer
			m := restoredNative(t, rows)
			if (m.Authorize("ws02", "ws07") == nil) != link.Paired || (m.AuthorizeFiles("ws02", "ws07") == nil) != xfer.Keyed ||
				m.AuthorizeFiles("ws02", "ws08") == nil || m.Authorize("ws02", "ws08") == nil {
				t.Fatal(link, xfer)
			}
		}
	}
	rows := nativeFixture()
	for _, k := range []string{"link", "xfer", "contacts", "groups"} {
		delete(rows["ws02"], k)
	}
	m := restoredNative(t, rows)
	c, _ := m.Get("ws02")
	if len(c.Contacts) != 1 || c.Contacts[0].Agent != "claude" || c.Link.Enabled || c.Xfer.Enabled {
		t.Fatal(c)
	}
}

func TestNativeStateRoutesAndExternalProfile(t *testing.T) {
	m := restoredNative(t, nativeFixture())
	for _, tc := range []struct{ chat, member, agent string }{{"主控", "", "claude"}, {"小李", "", "codex"}, {"项目组", "甲", "codex"}, {"项目组", "助手", ""}, {"主控", "甲", ""}, {"项目组", "", ""}} {
		r, e := m.Resolve("ws02", tc.chat, tc.member)
		if tc.agent == "" && e == nil || tc.agent != "" && (e != nil || r.Agent != tc.agent || r.WorkID != "ws07") {
			t.Fatal(tc, r, e)
		}
	}
	before, _ := m.NativeState()
	m.SetFeatures(Features{})
	after, e := m.NativeState()
	if e != nil || !bytes.Equal(before, after) {
		t.Fatal("external profile changed persisted workspace state")
	}
	m, e = LoadNativeState(after)
	if e != nil {
		t.Fatal(e)
	}
	m.SetFeatures(Features{})
	if m.Authorize("ws02", "ws07") == nil || m.AuthorizeFiles("ws02", "ws07") == nil {
		t.Fatal("feature gate lost")
	}
	m.SetFeatures(Features{Comm: true, Private: true, Group: true})
	if e = m.SetComponent("ws02", "wxbridge", false); e != nil {
		t.Fatal(e)
	}
	if _, e = m.Resolve("ws02", "主控", ""); e == nil {
		t.Fatal("bridge disabled")
	}
	if e = m.SetComponent("ws07", "files", false); e != nil || m.AuthorizeFiles("ws02", "ws07") == nil {
		t.Fatal("file access", e)
	}
}

func TestNativeStateRejectsInvalidOrCrossedRecords(t *testing.T) {
	for _, v := range []struct {
		id, key string
		value   any
	}{
		{"ws07", "state", "live"}, {"ws07", "createdAt", "2025-02-30T00:00:00Z"}, {"ws07", "components", map[string]any{"desktop": true, "rdp": true, "files": nil}},
		{"ws08", "user", "sample7"}, {"ws07", "user", "ws08"}, {"ws08", "port", 7774}, {"ws07", "port", 9000}, {"ws08", "openPorts", []int{18765}},
		{"ws07", "setupMissing", []string{"codex", "codex"}}, {"ws07", "cpus", 0}, {"ws07", "setupVersion", 1001}, {"ws07", "openPorts", []int{18765, 18764}},
		{"ws07", "egressType", "unsupported"}, {"ws07", "egressAuth", true}, {"ws07", "target", "ws08"}, {"ws07", "state", "destroyed"},
		{"ws02", "target", "ws02"}, {"ws02", "target", "ws04"}, {"ws02", "contact", "小李"}, {"ws02", "contacts", []Contact{}}, {"ws02", "state", "destroyed"},
		{"ws02", "link", Link{false, true}}, {"ws02", "xfer", Xfer{false, true}}, {"ws02", "link", map[string]any{"Enabled": true, "paired": true}},
		{"ws02", "xfer", map[string]any{"enabled": true, "keyed": nil}}, {"ws02", "Xfer", nil}, {"ws08", "groups", []Group{}},
	} {
		rows := nativeFixture()
		rows[v.id][v.key] = v.value
		if m, e := LoadNativeState(nativeInput(t, rows)); e != ErrInvalid || m != nil {
			t.Fatal("accepted invalid field", v)
		}
	}
	raw := string(nativeInput(t, nativeFixture()))
	for _, bad := range []string{raw + "{}", strings.Replace(raw, "true", "true,\"enabled\":false", 1), strings.Replace(raw, "\"paired\":true", "\"paired\":true,\"paired\":false", 1), strings.Replace(raw, "\"version\":1", "\"version\":1,\"version\":1", 1), strings.Replace(raw, "\"version\":1", "\"version\":2", 1), strings.Repeat(" ", 512<<10) + raw} {
		if _, e := LoadNativeState([]byte(bad)); e != ErrInvalid {
			t.Fatal("accepted invalid envelope")
		}
	}
}

func TestNativeStateRejectsReusedTargetsAndResidualRuntime(t *testing.T) {
	m := restoredNative(t, nativeFixture())
	if _, e := m.Observe("ws07", Observation{}); e != nil {
		t.Fatal(e)
	}
	if _, e := m.NativeState(); e != ErrState {
		t.Fatal("live state mismatch", e)
	}
	m = New()
	w, e := m.Create(CreateRequest{})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.Create(CreateRequest{Role: Comm, Target: w.ID, Contact: "主控"}); e != nil {
		t.Fatal(e)
	}
	if e = m.Destroy(w.ID, false); e != nil {
		t.Fatal(e)
	}
	if _, e = m.NativeState(); e != ErrState {
		t.Fatal("missing target")
	}
	r, e := m.Create(CreateRequest{})
	if e != nil || r.ID != w.ID {
		t.Fatal(r, e)
	}
	if _, e = m.NativeState(); e != ErrState {
		t.Fatal("recycled target")
	}
}

func TestNativeStateGrantLimitAndNoLossyNames(t *testing.T) {
	rows := nativeFixture()
	for i := 1; i <= 6; i++ {
		person := nativeFixture()["ws02"]
		person["port"], person["state"] = 7767+i, "stopped"
		rows[fmt.Sprintf("ws%02d", i)] = person
	}
	if m, err := LoadNativeState(nativeInput(t, rows)); m != nil || err != ErrInvalid {
		t.Fatal("too many file grants")
	}
	delete(rows, "ws06")
	m := restoredNative(t, rows)
	if m.AuthorizeFiles("ws02", "ws07") == nil || m.Authorize("ws02", "ws07") == nil {
		t.Fatal("stopped communication zone got access")
	}
	if err := m.Start("ws02"); err != nil || m.AuthorizeFiles("ws02", "ws07") != nil {
		t.Fatal("stopped grant failed to return after start", err)
	}
	raw := bytes.ReplaceAll(nativeInput(t, rows), []byte("主控"), []byte("\\ud800"))
	if _, err := LoadNativeState(raw); err != ErrInvalid {
		t.Fatal("lossy contact name")
	}
}

func TestNativeStateFailureAndRetry(t *testing.T) {
	rows := nativeFixture()
	rows["ws07"]["state"], rows["ws07"]["failedStep"] = "failed", "环境安装"
	m := restoredNative(t, rows)
	view, err := m.SetupStatus("ws07")
	if err != nil || view.FailedStep == nil || *view.FailedStep != "环境安装" || m.Authorize("ws02", "ws07") == nil {
		t.Fatal("failure not retained", view.FailedStep, err)
	}
	if err = m.Provision("ws07"); err != nil {
		t.Fatal(err)
	}
	doc, err := m.NativeState()
	if err != nil || bytes.Contains(doc, []byte("环境安装")) {
		t.Fatal("stale failure after provision", err)
	}
	if _, err = LoadNativeState(doc); err != nil {
		t.Fatal(err)
	}
}
