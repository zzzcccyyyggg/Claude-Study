package main

import (
	"bytes"
	"testing"
	"wscompute/workspace"
)

func modeAdmin(f *collectionFlow, args ...string) row {
	f.t.Helper()
	return f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: args}}, "admin")
}
func modeRequest(f *collectionFlow, id, mode string) {
	f.t.Helper()
	r := modeAdmin(f, "wxbridge-mode", id, mode)
	if r["ok"] != true {
		f.t.Fatal(r)
	}
	a := r["data"].(row)
	if len(a) != 2 || a["mode"] != mode || a["id"] != id {
		f.t.Fatal(a)
	}
}
func modeView(f *collectionFlow, actual, requested string, pending bool) row {
	f.t.Helper()
	n := len(f.z.history.Events)
	r := f.send(zoneInput{Op: "mode-status"}, "mode-status")
	if r["mode"] != actual || r["requested"] != requested || r["pending"] != pending || n != len(f.z.history.Events) {
		f.t.Fatal(r)
	}
	return r
}

func TestControlModeClockAndChat(t *testing.T) {
	f := collectionStart(t, false)
	modeRequest(f, "ws02", "manual")
	modeRequest(f, "ws02", "auto")
	modeView(f, "auto", "auto", true)
	f.restart()
	f.tick(bridgeTickInput{})
	r := modeView(f, "auto", "auto", false)
	if r["applied"] != uint64(1700000000000) {
		t.Fatal(r)
	}
	modeRequest(f, "ws02", "manual")
	modeView(f, "auto", "manual", false)
	if p := f.send(zoneInput{Op: "mode-poll"}, "mode-poll"); p["result"] != "stale" {
		t.Fatal(p)
	}
	f.tick(bridgeTickInput{ElapsedMS: 1})
	modeRequest(f, "ws02", "manual")
	f.tick(bridgeTickInput{})
	modeView(f, "manual", "manual", false)
	m := collectionMsg("manual-resume")
	m.Message.Text = "/继续"
	f.send(m, "reply")
	f.restart()
	f.tick(bridgeTickInput{})
	modeView(f, "auto", "manual", false)
}

func TestControlModeOfflineAndRetry(t *testing.T) {
	f := collectionStart(t, false)
	for _, pair := range []struct {
		id   string
		code int
		step string
	}{{"ws01", 3, "微信桥模式"}, {"ws08", 7, "状态"}} {
		if got := modeAdmin(f, "wxbridge-mode", pair.id, "manual"); got["code"] != pair.code || got["step"] != pair.step {
			t.Fatal(got)
		}
	}
	if modeAdmin(f, "stop", "ws02")["ok"] != true {
		t.Fatal("stop")
	}
	modeRequest(f, "ws02", "manual")
	f.tick(bridgeTickInput{})
	modeView(f, "auto", "manual", true)
	for _, backup := range []bool{true, false} {
		g := hostCycle(t, f, backup)
		modeView(g, "auto", "manual", true)
		if modeAdmin(g, "start", "ws02")["ok"] != true {
			t.Fatal("start")
		}
		for _, v := range []struct{ fault, actual string }{{"pause-error", "auto"}, {"sequence-error", "manual"}} {
			r := g.send(zoneInput{Op: "mode-poll", Mode: v.fault}, "mode-poll")
			if r["result"] != v.fault || r["have_applied"] != false {
				t.Fatal(r)
			}
			modeView(g, v.actual, "manual", true)
			g.restart()
		}
		g.send(zoneInput{Op: "bridge-pause", Params: []string{"off"}}, "bridge-pause")
		g.tick(bridgeTickInput{})
		modeView(g, "manual", "manual", false)
		g.send(zoneInput{Op: "bridge-pause", Params: []string{"--here"}, Answer: " 是 "}, "bridge-pause")
		g.restart()
		g.tick(bridgeTickInput{})
		modeView(g, "auto", "manual", false)
	}
}
func TestControlModeLocalPrompt(t *testing.T) {
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "bridge-pause", Params: []string{"--here"}, Answer: "ignore this pasted answer"}, "bridge-pause")
	f.send(zoneInput{Op: "bridge-pause", Params: []string{"--here"}, Answer: " YES "}, "bridge-pause")
	n := len(f.z.history.Events)
	f.send(zoneInput{Op: "bridge-pause", Params: []string{"--here", "status"}}, "bridge-pause")
	if len(f.z.history.Events) != n {
		t.Fatal("read appended history")
	}
	data := f.send(zoneInput{Op: "checkpoint"}, "checkpoint")["snapshot"].([]byte)
	if bytes.Contains(data, []byte("pasted answer")) || bytes.Contains(data, []byte(" YES ")) {
		t.Fatal("raw input logged")
	}
	f.restart()
	modeView(f, "manual", "", false)
	f.reject(zoneInput{Op: "bridge-pause", Mode: "on"})
	f.reject(zoneInput{Op: "mode-status", ID: "ws01"})
	f.reject(zoneInput{Op: "mode-poll", Mode: "random-error"})
	f.reject(zoneInput{Op: "mode", Mode: "auto", Sequence: 1 << 63})
}

func TestControlModeBeforeFirstStart(t *testing.T) {
	m := workspace.New()
	w, e := m.Create(workspace.CreateRequest{User: "testwork"})
	if e != nil {
		t.Fatal(e)
	}
	c, e := m.Create(workspace.CreateRequest{Role: workspace.Comm, Contact: "甲", Target: w.ID})
	if e != nil {
		t.Fatal(e)
	}
	z := newZoneHost(m)
	defer z.close()
	r := z.admin(&adminInput{Argv: []string{"wxbridge-mode", c.ID, "manual"}})
	if r["ok"] != true || z.routes[c.ID] != nil || z.modeStatus(c.ID)["pending"] != true {
		t.Fatal(r)
	}
	if err := z.activate(c.ID); err != nil {
		t.Fatal(err)
	}
	if z.controlMode != "manual" || z.wechat.Mode() != "auto" || len(z.unboundModes) > 0 {
		t.Fatal(z.modeStatus(c.ID))
	}
}

func TestControlModePanel(t *testing.T) {
	f := collectionStart(t, false)
	p := &localPanel{host: panelFixtureHost, z: f.z}
	step := func(op string) row {
		t.Helper()
		var r row
		panelJSON(t, p, panelFixtureRequest(t, "POST", panelEventPath, "{\"op\":\""+op+"\"}"), 200, "", &r)
		return r
	}
	f.panel("POST", "/ws02/wxbridge-mode", "{\"mode\":\"manual\"}", 200)
	if r := step("mode-status"); r["pending"] != true || r["mode"] != "auto" {
		t.Fatal(r)
	}
	if rec := f.detail("ws02"); rec["modeRequest"] != "manual" {
		t.Fatal(rec)
	}
	if r := step("mode-poll"); r["pending"] != false || r["mode"] != "manual" {
		t.Fatal(r)
	}
	if rec := f.detail("ws02"); rec["modeRequest"] != nil {
		t.Fatal(rec)
	}
	f.restart()
	modeView(f, "manual", "manual", false)
}
