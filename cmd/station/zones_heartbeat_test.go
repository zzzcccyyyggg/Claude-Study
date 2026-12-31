package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

func TestHeartbeatHomeSession(t *testing.T) {
	base := t.TempDir()
	session := filepath.Join(base, "store")
	home := filepath.Join(base, "home")
	another := filepath.Join(base, "copy")
	path := func(dir string) string { return filepath.Join(dir, "ws02", ".wxbridge", "status.json") }
	run := func(o homeOptions, ops ...string) string {
		t.Helper()
		var out bytes.Buffer
		if e := runStoredHomes(t.Context(), strings.NewReader(strings.Join(ops, "\n")), &out, session, false, stationToolset{}, o); e != nil {
			t.Fatal(e)
		}
		if strings.Contains(out.String(), `"action":"error"`) {
			t.Fatal(out.String())
		}
		return out.String()
	}
	read := func(p string) []byte {
		t.Helper()
		b, e := os.ReadFile(p)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	status := `{"op":"admin","admin":{"argv":["wxbridge-status","ws02"]}}`
	detail := `{"op":"panel-api","api":{"method":"GET","path":"/api/workspaces/ws02"}}`
	tick := `{"op":"bridge-tick","tick":{"window":"logged-out"}}`
	result := run(homeOptions{dir: home, publish: true}, status, detail, tick, `{"op":"advance","seconds":105}`, status, detail)
	if strings.Count(result, `"state":"absent"`) != 2 || strings.Count(result, `"age":105`) != 2 {
		t.Fatal(result)
	}
	body := read(path(home))
	if !bytes.Contains(body, []byte(`"state":"logged-out"`)) || bytes.Contains(body, []byte("主控")) {
		t.Fatal(string(body))
	}
	saved := filepath.Join(session, "session.json")
	before := read(saved)
	if e := os.WriteFile(path(home), []byte(`{"state":"paused","manual":true,"why":"private","notes":["untrusted-marker"]}`), 0600); e != nil {
		t.Fatal(e)
	}
	mirror := read(path(home))
	got := run(homeOptions{dir: home, publish: false}, status, detail, `{"op":"bridge-describe"}`)
	if strings.Contains(got, "untrusted-marker") || strings.Count(got, `"state":"paused"`) != 2 || !strings.Contains(got, "logged-out") {
		t.Fatal(got)
	}
	if !bytes.Equal(read(saved), before) || !bytes.Equal(read(path(home)), mirror) {
		t.Fatal("read changed session or file")
	}
	got = run(homeOptions{dir: another, publish: true}, status, detail)
	if strings.Count(got, `"age":105`) != 2 || !bytes.Equal(body, read(path(another))) {
		t.Fatal(got)
	}
	if e := runStoredHomes(t.Context(), strings.NewReader(tick), &bytes.Buffer{}, session, false, stationToolset{}, homeOptions{dir: home, publish: true}); e == nil {
		t.Fatal("reused home")
	}
	if !bytes.Equal(read(saved), before) || !bytes.Equal(read(path(home)), mirror) {
		t.Fatal("failed attach wrote data")
	}
}

func TestHeartbeatHomeMultipleRoutes(t *testing.T) {
	f := collectionStart(t, true)
	h := filepath.Join(t.TempDir(), "homes")
	if err := f.z.attachHomes(homeOptions{dir: h, publish: true}); err != nil {
		t.Fatal(err)
	}
	f.create(`{"name":"工作甲"}`, "ws01")
	f.create(`{"name":"通信甲","role":"comm","target":"ws01","user":"alpha_comm"}`, "ws02")
	f.tick(bridgeTickInput{Window: "logged-out"})
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"工作乙"}`, "ws03")
	f.create(`{"name":"通信乙","role":"comm","target":"ws03","user":"beta_comm"}`, "ws04")
	f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{NoPeers: true}})
	if !f.z.publishHeartbeats() {
		t.Fatal("publish failed")
	}
	for id, want := range map[string]string{"ws02": "logged-out", "ws04": "not-ready"} {
		st := modeAdmin(f, "wxbridge-status", id)["data"].(row)["status"].(workspace.BridgeStatus)
		if st.State != want || st.ID != id || st.Age == nil {
			t.Fatal(id, st)
		}
		if _, e := os.Stat(filepath.Join(h, id)); !os.IsNotExist(e) {
			t.Fatal("used workspace ID instead of managed username")
		}
	}
	if f.detail("ws02")["wxbridge"] != nil {
		t.Fatal("card for stopped role")
	}
	if e := os.WriteFile(filepath.Join(h, "alpha_comm", ".wxbridge", "status.json"), []byte(""), 0600); e != nil {
		t.Fatal(e)
	}
	st := modeAdmin(f, "wxbridge-status", "ws02")["data"].(row)["status"].(workspace.BridgeStatus)
	if st.State != "unknown" || st.Age != nil {
		t.Fatal(st)
	}
}

func TestHeartbeatHomeRetryAndDelay(t *testing.T) {
	f := collectionStart(t, false)
	h := filepath.Join(t.TempDir(), "heartbeat")
	if e := f.z.attachHomes(homeOptions{dir: h, publish: true}); e != nil {
		t.Fatal(e)
	}
	c, _ := f.z.manager.Get("ws02")
	m := &f.z.loop.monitor
	m.publish(row{"state": "diag"}, f.z.now, time.Second)
	if !f.z.publishHeartbeats() || f.z.lastHeartbeat(c) != nil {
		t.Fatal("early observation")
	}
	f.z.now = f.z.now.Add(time.Second)
	blocker := filepath.Join(h, c.User)
	if e := os.WriteFile(blocker, []byte("untouched"), 0600); e != nil {
		t.Fatal(e)
	}
	if f.z.publishHeartbeats() {
		t.Fatal("expected failure")
	}
	if raw, e := os.ReadFile(blocker); e != nil || string(raw) != "untouched" {
		t.Fatal("overwrote conflict")
	}
	if e := os.Remove(blocker); e != nil {
		t.Fatal(e)
	}
	if !f.z.publishHeartbeats() || !bytes.Equal(f.z.lastHeartbeat(c), m.read(f.z.now)) {
		t.Fatal("retry")
	}
	f.z.now = f.z.now.Add(time.Second)
	m.publish(row{"state": "running"}, f.z.now, 0)
	if !f.z.publishHeartbeats() || !bytes.Equal(f.z.lastHeartbeat(c), m.read(f.z.now)) {
		t.Fatal("replacement")
	}
	f.z.allocation++
	if f.z.lastHeartbeat(c) != nil {
		t.Fatal("heartbeat from a previous allocation leaked")
	}
}

func TestHeartbeatOptions(t *testing.T) {
	base := t.TempDir()
	session := filepath.Join(base, "session")
	dir := filepath.Join(base, "home")
	for _, args := range [][]string{{"-bridge-homes"}, {"-bridge-homes", session}, {"-publish-homes", base}, {"-publish-homes", filepath.Join(session, "homes")}, {"-publish-homes", dir, "-bridge-homes", dir}} {
		if _, _, e := storedOptions(session, args); e == nil {
			t.Fatal(args)
		}
	}
	opt, _, err := storedOptions(session, []string{"-publish-homes", dir})
	if err != nil || !opt.publish || opt.dir != dir {
		t.Fatal(err)
	}
}

func TestPanelHeartbeatPoll(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	p := f.p
	h := filepath.Join(t.TempDir(), "homes")
	if e := p.z.attachHomes(homeOptions{dir: h, publish: true}); e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(t.TempDir(), "session")
	store, e := wxbridge.OpenStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	p.z.store = store
	p.z.history = &zoneHistory{Version: 1, Epoch: p.z.now, QueueClock: true}
	start := p.z.now
	for _, body := range []string{`{"op":"bridge-poll","seconds":20}`, `{"op":"bridge-poll","tick":{}}`, `{"op":"bridge-tick","tick":{}}`} {
		panelJSON(t, p, panelFixtureRequest(t, "POST", panelEventPath, body), 400, "INVALID_EVENT", nil)
	}
	if !p.z.now.Equal(start) {
		t.Fatal("rejected input affected time")
	}
	for _, op := range []string{"bridge-poll", "bridge-status", "bridge-status"} {
		var out row
		panelJSON(t, p, panelFixtureRequest(t, "POST", panelEventPath, `{"op":"`+op+`"}`), 200, "", &out)
		if op == "bridge-poll" && (out["action"] != "bridge-tick" || out["heartbeat_error"] != nil) {
			t.Fatal(out)
		}
	}
	if !p.z.now.Equal(start.Add(10*time.Second)) || len(p.z.history.Events) != 1 || p.z.history.Events[0].Request.Op != "bridge-tick" {
		t.Fatal("incorrect clock or history")
	}
	raw, e := workspace.ReadBridgeHome(h, "ws02")
	if e != nil || !bytes.Equal(raw, p.z.loop.monitor.read(p.z.now)) {
		t.Fatal(e, string(raw))
	}
	reopened, e := loadStored(t.Context(), store, false)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.close()
	if !bytes.Equal(reopened.loop.monitor.read(reopened.now), raw) {
		t.Fatal("lost committed poll")
	}
}

func TestPanelHeartbeatLifetimes(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	p := f.p
	var scheduled []func()
	p.enqueueBridge = func(fn func()) { scheduled = append(scheduled, fn) }
	flush := func() {
		t.Helper()
		if len(scheduled) != 1 {
			t.Fatal(len(scheduled))
		}
		scheduled[0]()
		scheduled = nil
	}
	h := filepath.Join(t.TempDir(), "homes")
	if err := p.z.attachHomes(homeOptions{dir: h, publish: true}); err != nil {
		t.Fatal(err)
	}
	write := func(state string) {
		t.Helper()
		p.z.loop.monitor.publish(row{"state": state, "manual": false, "notes": []string{"not-public"}}, p.z.now, 0)
		if !p.z.publishHeartbeats() {
			t.Fatal("write failed")
		}
	}
	detail := func() any { return f.call("GET", "/ws02", "", 200)["wxbridge"] }
	list := func() any { return f.list()["ws02"]["wxbridge"] }
	check := func(v any, state string, age int) {
		t.Helper()
		b, _ := json.Marshal(v)
		x, ok := v.(row)
		if !ok || x["state"] != state || age >= 0 && x["age"] != float64(age) || age < 0 && x["age"] != nil || bytes.Contains(b, []byte("not-public")) {
			t.Fatal(string(b))
		}
	}
	if list() != nil || list() != nil || detail() != nil {
		t.Fatal("first request did not leave pending refresh")
	}
	f.now = f.now.Add(10 * time.Second)
	flush()
	check(detail(), "absent", -1)
	write("paused")
	p.z.now = p.z.now.Add(5 * time.Second)
	f.now = f.now.Add(3*time.Second - time.Nanosecond)
	check(detail(), "absent", -1)
	f.now = f.now.Add(time.Nanosecond)
	check(detail(), "paused", 5)
	p.z.now = p.z.now.Add(80 * time.Second)
	write("diag")
	f.now = f.now.Add(15*time.Second - time.Nanosecond)
	check(list(), "paused", 5)
	if len(scheduled) != 0 {
		t.Fatal("refreshed before expiry")
	}
	f.now = f.now.Add(time.Nanosecond)
	check(list(), "paused", 5)
	check(detail(), "paused", 5)
	flush()
	check(list(), "diag", 0)
	write("no-window")
	f.call("POST", "/ws02/wxbridge-mode", `{"mode":"manual"}`, 200)
	check(detail(), "no-window", 0)
	if len(scheduled) != 0 {
		t.Fatal("detail must wait for its own refresh")
	}
	f.call("POST", "/ws02/stop", "{}", 200)
	if detail() != nil || list() != nil {
		t.Fatal("cached status for stopped area")
	}
}
