package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"wscompute/workspace"
	"wscompute/wxbridge"
)

func TestWatchHeartbeatReadOnly(t *testing.T) {
	t.Run("direct ticks", func(t *testing.T) {
		f := collectionStart(t, false)
		if s := f.detail("ws02")["wxbridge"].(*workspace.BridgeStatus); s.State != "running" {
			t.Fatal("initial component view", s)
		}
		f.tick(bridgeTickInput{Window: "logged-out"})
		check := func(state string, age int64, manual bool) {
			t.Helper()
			before := len(f.z.history.Events)
			desktop := f.send(zoneInput{Op: "bridge-describe"}, "bridge-describe")
			if desktop["fresh"] != (age <= 90) {
				t.Fatal("freshness", age, desktop)
			}
			want := workspace.ParseBridgeStatus(desktop["status"].(json.RawMessage), f.z.now.Unix())
			if want.State != state || want.Age == nil || *want.Age != age || want.Manual == nil || *want.Manual != manual {
				t.Fatal("desktop projection", want)
			}
			card := f.detail("ws02")["wxbridge"].(*workspace.BridgeStatus)
			list := f.panel("GET", "", "", 200)["data"].([]row)
			if !reflect.DeepEqual(*card, want) || !reflect.DeepEqual(list[1]["wxbridge"], card) {
				t.Fatal("panel did not read the same heartbeat", card, want)
			}
			want.ID = "ws02"
			admin := modeAdmin(f, "wxbridge-status", "ws02")["data"].(row)["status"]
			if !reflect.DeepEqual(admin, want) || len(f.z.history.Events) != before {
				t.Fatal("administrative read refreshed or persisted a heartbeat", admin, want)
			}
		}
		check("logged-out", 0, false)
		f.send(zoneInput{Op: "advance", Seconds: 90}, "flushed")
		check("logged-out", 90, false)
		f.send(zoneInput{Op: "bridge-status-file"}, "bridge-status-file")
		f.send(zoneInput{Op: "advance", Seconds: 1}, "flushed")
		f.restart()
		check("logged-out", 91, false)
		f.tick(bridgeTickInput{})
		check("running", 0, false)
		f.tick(bridgeTickInput{ElapsedMS: 9999})
		check("running", 9, false)
		f.tick(bridgeTickInput{ElapsedMS: 1})
		check("running", 0, false)
		modeRequest(f, "ws02", "manual")
		f.tick(bridgeTickInput{ElapsedMS: 30000, Window: "no-window"})
		check("no-window", 0, true)
	})
	t.Run("per communication area", func(t *testing.T) {
		f := collectionStart(t, true)
		f.create(`{"name":"工作甲"}`, "ws01")
		f.create(`{"name":"通信甲","role":"comm","target":"ws01"}`, "ws02")
		f.tick(bridgeTickInput{Window: "logged-out"})
		f.panel("POST", "/ws02/stop", "", 200)
		f.create(`{"name":"工作乙"}`, "ws03")
		f.create(`{"name":"通信乙","role":"comm","target":"ws03"}`, "ws04")
		f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{NoPeers: true}})
		f.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
		f.send(zoneInput{Op: "advance", Seconds: 8}, "flushed")
		f.restart()
		if _, exists := f.detail("ws02")["wxbridge"]; exists {
			t.Fatal("stopped area published a card")
		}
		s := f.detail("ws04")["wxbridge"].(*workspace.BridgeStatus)
		if s.State != "not-ready" || s.Why == nil || *s.Why != "no-peers" || s.Age == nil || *s.Age != 8 || s.Contacts == nil || *s.Contacts != 0 {
			t.Fatal("wrong communication area's heartbeat", s)
		}
	})
	t.Run("legacy mode receipt", func(t *testing.T) {
		f := collectionStart(t, false)
		f.z.legacyMode = true
		f.tick(bridgeTickInput{Window: "logged-out"})
		old := modeAdmin(f, "wxbridge-mode", "ws02", "manual")["data"].(row)["status"].(workspace.BridgeStatus)
		if old.State != "paused" {
			t.Fatal(old)
		}
		for i := range f.z.history.Events {
			f.z.history.Events[i].Revision = 14
		}
		f.restart()
		if current := f.detail("ws02")["wxbridge"].(*workspace.BridgeStatus); current.State != "logged-out" {
			t.Fatal("historical mode projected over heartbeat", current)
		}
	})
	f := collectionStart(t, false)
	q := zoneInput{Op: "bridge-describe"}
	if first := f.send(q, q.Op); first["fresh"] != false || len(f.z.history.Events) != 0 {
		t.Fatal(first)
	}
	f.reject(zoneInput{Op: q.Op, ID: "foreign"})
	f.reject(zoneInput{Op: "bridge-watch", Mode: "interrupt"})
	f.send(zoneInput{Op: "bridge-watch", Mode: "start"}, "bridge-watch")
	f.tick(bridgeTickInput{Window: "logged-out"})
	fresh := f.send(q, q.Op)
	if fresh["fresh"] != true || !strings.Contains(fresh["text"].(string), "扫码") {
		t.Fatal(fresh)
	}
	wait := f.tick(bridgeTickInput{ElapsedMS: 999, Screen: loopView("主控", "不应保存")})
	if wait["observed"] != false || wait["wait_ms"] != int64(1) {
		t.Fatal(wait)
	}
	events := f.z.history.Events
	if len(events) != 3 || events[2].Request.Tick.Screen != nil {
		t.Fatal("sleep recorded an ignored input")
	}
	f.restart()
	if got := f.send(q, q.Op); !reflect.DeepEqual(got["status"], fresh["status"]) || got["watch"].(wxbridge.WatchStep).WaitMS != 1 {
		t.Fatal(got)
	}
	f.send(zoneInput{Op: "advance", Seconds: 91}, "flushed")
	stale := f.send(q, q.Op)
	if stale["fresh"] != false || !strings.Contains(stale["text"].(string), "1 分钟前") || !reflect.DeepEqual(stale["status"], fresh["status"]) {
		t.Fatal(stale)
	}
	if x := f.tick(bridgeTickInput{}); x["state"] != "running" || x["watch"].(wxbridge.WatchStep).Generation != 1 {
		t.Fatal(x)
	}
}

func TestWatchIdleAndInterrupt(t *testing.T) {
	f := collectionStart(t, false)
	launch := zoneInput{Op: "bridge-watch", Mode: "once"}
	f.send(launch, launch.Op)
	f.reject(zoneInput{Op: "bridge-watch", Mode: "invalid"})
	idle := f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{NoPeers: true}})
	if idle["watch"].(wxbridge.WatchStep).Phase != "idle" {
		t.Fatal(idle)
	}
	if y := f.tick(bridgeTickInput{ElapsedMS: 4999}); y["observed"] != false {
		t.Fatal(y)
	}
	x := f.tick(bridgeTickInput{ElapsedMS: 1, Connection: &bridgeConnectionInput{}})
	if x["exit_code"] != 4 || x["watch"].(wxbridge.WatchStep).Code != 4 {
		t.Fatal(x)
	}
	if x = f.tick(bridgeTickInput{ElapsedMS: 30000}); x["observed"] != false {
		t.Fatal(x)
	}
	f.send(launch, launch.Op)
	f.tick(bridgeTickInput{})
	end := f.send(zoneInput{Op: "bridge-watch", Mode: "interrupt"}, launch.Op)
	if step := end["watch"].(wxbridge.WatchStep); step.Phase != "stopped" || step.Code != 0 || step.Generation != 2 {
		t.Fatal(end)
	}
	f.restart()
	if f.z.loop.monitor.watch.Active() {
		t.Fatal("once restarted")
	}
}

func TestWatchDisabledAndRecovered(t *testing.T) {
	f := collectionStart(t, false)
	if err := f.z.manager.SetComponent("ws02", "wxbridge", false); err != nil {
		t.Fatal(err)
	}
	if v := f.send(zoneInput{Op: "bridge-watch", Mode: "start"}, "bridge-watch"); v["exit_code"] != 3 || f.z.loop.monitor.watch != nil {
		t.Fatal(v)
	}
	f.send(zoneInput{Op: "bridge-watch"}, "bridge-watch")
	if v := f.tick(bridgeTickInput{}); v["observed"] != false || v["state"] != "off" {
		t.Fatal(v)
	}
	if err := f.z.manager.SetComponent("ws02", "wxbridge", true); err != nil {
		t.Fatal(err)
	}
	if v := f.tick(bridgeTickInput{ElapsedMS: 5000}); v["observed"] != true || v["state"] != "running" {
		t.Fatal(v)
	}
	if err := f.z.manager.SetComponent("ws02", "wxbridge", false); err != nil {
		t.Fatal(err)
	}
	if v := f.tick(bridgeTickInput{ElapsedMS: 1000}); v["exit_code"] != 3 || v["watch"].(wxbridge.WatchStep).Phase != "off" {
		t.Fatal(v)
	}
}

func TestWatchHostFixtures(t *testing.T) {
	f := collectionStart(t, false)
	h := workspace.ReadyHostStatusSnapshot()
	h.FirewallOK = false
	raw, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	out := f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"host-status"}, Payload: raw}}, "admin")
	summary, ok := out["data"].(workspace.HostStatusReport)
	if !ok || summary.Prepared || len(summary.Missing) != 1 || summary.Missing[0] != "firewall" || len(f.z.history.Events) != 0 {
		t.Fatal(out)
	}
}
