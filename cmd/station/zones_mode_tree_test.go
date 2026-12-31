package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func runtimeModeRoot(t *testing.T, z *zoneSession) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "tree")
	if err := z.attachHomes(homeOptions{dir: root, runtime: true, publish: true}); err != nil {
		t.Fatal(err)
	}
	return root
}

func runtimeRequestPath(root string) string {
	return filepath.Join(root, "etc", "workspace-mgr", "wxbridge", "ws02", "mode.json")
}

func TestRuntimeModeExternal(t *testing.T) {
	f := collectionStart(t, false)
	path := runtimeRequestPath(runtimeModeRoot(t, f.z))
	modeRequest(f, "ws02", "manual")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	poll := zoneInput{Op: "mode-poll"}
	if r := f.send(poll, "mode-poll"); r["result"] != "absent" || r["sequence"] != int64(0) {
		t.Fatal(r)
	}
	modeView(f, "auto", "", false)
	f.restart()
	root := runtimeModeRoot(t, f.z)
	path = runtimeRequestPath(root)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"mode":"manual","seq":0,"unused":"do-not-archive"}`), 0600); err != nil {
		t.Fatal(err)
	}
	f.send(poll, "mode-poll")
	if r := modeView(f, "manual", "manual", false); r["have_applied"] != true || r["applied"] != uint64(0) {
		t.Fatal(r)
	}
	f.send(restartMessage("a", "/继续"), "reply")
	if p, e := f.z.homes.modes.Pause("ws02"); e != nil || p {
		t.Fatal(p, e)
	}
	if r := f.send(poll, "mode-poll"); r["result"] != "stale" {
		t.Fatal(r)
	}
	f.restart()
	runtimeModeRoot(t, f.z)
	modeView(f, "auto", "manual", false)
	if err := f.z.homes.modes.SetPause("ws02", true); err != nil {
		t.Fatal(err)
	}
	desktop := func(cmd string) row {
		return f.send(zoneInput{Op: "bridge-pause", Params: []string{cmd}}, "bridge-pause")
	}
	n := len(f.z.history.Events)
	if r := desktop("status"); r["mode"] != "manual" || len(f.z.history.Events) != n {
		t.Fatal(r)
	}
	modeView(f, "auto", "manual", false)
	if r := desktop("off"); r["changed"] != true || r["mode"] != "auto" {
		t.Fatal(r)
	}
	if p, e := f.z.homes.modes.Pause("ws02"); e != nil || p {
		t.Fatal(p, e)
	}
	blob, e := json.Marshal(f.z.history)
	if e != nil || bytes.Contains(blob, []byte("do-not-archive")) || bytes.Contains(blob, []byte("TestRuntimeModeExternal")) {
		t.Fatal("unexpected raw input", e)
	}
	f.restart()
	modeView(f, "auto", "manual", false)
}

func TestRuntimeModeRetain(t *testing.T) {
	f := collectionStart(t, true)
	root := runtimeModeRoot(t, f.z)
	f.create(`{"name":"工作原"}`, "ws01")
	f.create(`{"name":"通讯原","role":"comm","target":"ws01","user":"alpha_comm"}`, "ws02")
	modeRequest(f, "ws02", "manual")
	f.tick(bridgeTickInput{ElapsedMS: 1250})
	if !f.z.publishHeartbeats() {
		t.Fatal("heartbeat")
	}
	f.panel("POST", "/ws02/destroy", `{"name":"通讯原","deleteHome":false}`, 200)
	check := func() {
		t.Helper()
		if _, err := os.Stat(runtimeRequestPath(root)); !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if p, s, h, e := f.z.homes.modes.State("alpha_comm"); e != nil || !p || !h || s != 1700000000000 {
			t.Fatal(p, s, h, e)
		}
		if _, e := os.Stat(filepath.Join(root, "home", "alpha_comm", ".wxbridge", "status.json")); e != nil {
			t.Fatal(e)
		}
	}
	check()
	f.create(`{"name":"工作乙"}`, "ws03")
	f.create(`{"name":"通讯乙","role":"comm","target":"ws03","user":"beta_comm"}`, "ws04")
	// A retired control directory must not be revisited during another poll.
	if err := os.MkdirAll(runtimeRequestPath(root), 0700); err != nil {
		t.Fatal(err)
	}
	modeRequest(f, "ws04", "manual")
	f.send(zoneInput{Op: "mode-poll"}, "mode-poll")
	modeView(f, "manual", "manual", false)
	f.restart()
	root = runtimeModeRoot(t, f.z)
	check()
	f.panel("POST", "/ws04/destroy", `{"name":"通讯乙","deleteHome":true}`, 200)
	f.panel("POST", "/ws03/destroy", `{"name":"工作乙","deleteHome":true}`, 200)
	f.panel("POST", "/ws02/destroy", `{"name":"通讯原","deleteHome":true}`, 200)
	for _, name := range []string{"status.json", "modeseq.json", "pause"} {
		if _, err := os.Stat(filepath.Join(root, "home", "alpha_comm", ".wxbridge", name)); !os.IsNotExist(err) {
			t.Fatal(name, err)
		}
	}
	f.create(`{"name":"通讯新","role":"comm","target":"ws01","user":"alpha_comm"}`, "ws02")
	if f.z.comm != "ws02" {
		f.send(zoneInput{Op: "use-comm", ID: "ws02"}, "use-comm")
	}
	if r := f.send(zoneInput{Op: "mode-poll"}, "mode-poll"); r["result"] != "absent" || r["have_applied"] != false {
		t.Fatal(r)
	}
	f.restart()
	modeView(f, "auto", "", false)
}

func TestRuntimeModeObserve(t *testing.T) {
	f := newInflightFixture(t)
	runtimeModeRoot(t, f.z)
	frame := func(id string, lines ...string) zoneInput {
		return zoneInput{Op: "observe", ID: id, Panel: interruptedFrame(t, "主控", lines)}
	}
	f.send(frame("initial", "已有"), "observed")
	modeRequest(f.collectionFlow, "ws02", "manual")
	f.reject(zoneInput{Op: "observe", ID: "bad", Panel: &panelInput{}})
	modeView(f.collectionFlow, "auto", "manual", true)
	r := f.send(frame("pause", "已有", "@codex 测试"), "observed")
	for _, item := range r["items"].([]row) {
		if item["action"] == "forward" {
			t.Fatal(item)
		}
	}
	modeView(f.collectionFlow, "manual", "manual", false)
	f.reopen(true)
	runtimeModeRoot(t, f.z)
	if err := f.z.homes.modes.Request("ws02", "auto", f.z.now.UnixMilli()+1); err != nil {
		t.Fatal(err)
	}
	f.send(frame("next", "已有", "@codex 测试", "@codex 新消息"), "observed")
	if m := f.stored().Incoming; m == nil || m.Mode == nil || m.Panel == nil || m.Tick != nil {
		t.Fatal(m)
	}
	f.reopen(false)
	modeView(f.collectionFlow, "auto", "auto", false)
	f.reopen(true)
	modeView(f.collectionFlow, "auto", "auto", false)
}

func TestRuntimeModeCrash(t *testing.T) {
	for _, screen := range []bool{false, true} {
		f := newInflightFixture(t)
		if screen {
			f.send(controlRoster("主控"), "roster")
			f.tick(bridgeTickInput{ElapsedMS: 1250, Screen: loopView("主控", "原有")})
			f.reopen(true)
		}
		runtimeModeRoot(t, f.z)
		if e := f.z.homes.modes.Request("ws02", "auto", 45); e != nil {
			t.Fatal(e)
		}
		q := restartMessage("private-msg", "核对")
		if screen {
			f.tick(bridgeTickInput{ElapsedMS: 1250, Screen: loopView("主控", "原有", "第一条", "第二条")})
		} else {
			f.send(q, "forward")
		}
		m := f.stored().Incoming
		if m == nil || m.Mode == nil || m.Mode.Seq != 45 || (m.Tick != nil) != screen {
			t.Fatal(screen, m)
		}
		f.reopen(false)
		if r := modeView(f.collectionFlow, "auto", "auto", false); r["applied"] != uint64(45) {
			t.Fatal(r)
		}
		if screen {
			if len(f.z.turns) != 1 || len(f.z.dispatch.notes) != 2 {
				t.Fatal(f.z.turns, f.z.dispatch.notes)
			}
		} else {
			f.verifyDuplicate(q)
		}
		f.reopen(true)
		runtimeModeRoot(t, f.z)
		if _, s, h, e := f.z.homes.modes.State("ws02"); e != nil || !h || s != 45 {
			t.Fatal(s, h, e)
		}
	}
}

func TestRuntimeModeReplay(t *testing.T) {
	f := collectionStart(t, false)
	modeRequest(f, "ws02", "manual")
	f.z.history.Events[0].Revision = 29
	f.restart()
	runtimeModeRoot(t, f.z)
	f.send(zoneInput{Op: "mode-poll"}, "mode-poll")
	f.tick(bridgeTickInput{})
	f.restart()
	modeView(f, "manual", "manual", false)
	for i, change := range []func(*zoneRecord){
		func(r *zoneRecord) { r.Mode.Comm = "ws03" },
		func(r *zoneRecord) { r.Mode.Allocation++ },
		func(r *zoneRecord) { r.Mode.Failure = "bad" },
		func(r *zoneRecord) { r.Mode.Seq = -1 },
		func(r *zoneRecord) { r.Revision = 29 },
		func(r *zoneRecord) { r.Request = zoneInput{Op: "mode-status"} },
	} {
		h := *f.z.history
		h.Events = slices.Clone(h.Events)
		m := *h.Events[1].Mode
		h.Events[1].Mode = &m
		change(&h.Events[1])
		if _, e := replayConnectionHistory(t, &h); e == nil {
			t.Fatal("accepted invalid reading", i)
		}
	}
	root := runtimeModeRoot(t, f.z)
	path := runtimeRequestPath(root)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	n := len(f.z.history.Events)
	if r := modeAdmin(f, "wxbridge-mode", "ws02", "auto"); r["code"] != 6 || len(f.z.history.Events) != n {
		t.Fatal(r)
	}
	modeView(f, "manual", "manual", false)
}
