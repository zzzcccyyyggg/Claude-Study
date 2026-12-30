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
