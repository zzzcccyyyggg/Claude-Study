package main

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/workspace"
)

func policyAdmin(f *collectionFlow, op, id, raw string) row {
	f.t.Helper()
	return f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"compute", op, id}, Payload: json.RawMessage(raw)}}, "admin")
}

func TestStationPolicyErrors(t *testing.T) {
	f := collectionStart(t, false)
	for _, c := range []struct {
		op, id, raw string
		code        int
		step, msg   string
	}{
		{"renew", "ws02", "{}", 3, "本地算力站", "通讯区没有本地算力站"},
		{"stations", "ws08", "{}", 7, "状态", "编号不存在"},
		{"stations", "ws01", `{"labels":{"2":"bad?"}}`, 2, "参数校验", "备注只能用中文、字母、数字、空格和 ._-"},
		{"stations", "ws01", `{"labels":{"1":"a2345678901234567"}}`, 2, "参数校验", "请求不合法"},
		{"renew", "ws01", `{"slot":1,"days":true}`, 2, "参数校验", "请求不合法"},
		{"renew", "ws01", `{"slot":3,"days":3650}`, 3, "本地算力站", "3 号还没有配对的电脑"},
		{"set", "ws01", `{"tiers":["task","script"]}`, 3, "本地算力站", "超过这台服务器安装时选的上限"},
	} {
		if v := policyAdmin(f, c.op, c.id, c.raw); !reflect.DeepEqual(v, adminFailure(c.code, c.step, c.msg)) {
			t.Fatal(c, v)
		}
	}
	if len(f.z.history.Events) != 0 {
		t.Fatal("rejections persisted")
	}
	if _, e := f.z.manager.LoadHostProfile([]byte("COMPUTE=off")); e != nil {
		t.Fatal(e)
	}
	for _, op := range []string{"stations", "set", "renew"} {
		v := policyAdmin(f, op, "ws01", "{}")
		if v["code"] != 3 || v["message"] != "这台服务器安装时没有选本地算力站" {
			t.Fatal(v)
		}
	}
	if v := policyAdmin(f, "remove", "ws01", "{}"); v["ok"] != true {
		t.Fatal(v)
	}
}

const policyReading = `{"slots":[{"slot":1,"body":{"online":true,"version":"0.41.0","rtt_ms":3,"last_xfer":{"kind":"get","bytes":17,"ms":2,"at":"2023-11-14T22:12:00Z"}}}]}`

func TestStationPolicyRetainedAndRemoved(t *testing.T) {
	f := collectionStart(t, false)
	telemetryAdmin(f, policyReading)
	f.send(zoneInput{Op: "advance", Seconds: 80}, "flushed")
	for _, row := range []workspace.Station{{Slot: 1}, {Slot: 1, Online: true, Paused: true}, {Slot: 1, Online: true}} {
		rows := []workspace.Station{row, {Slot: 2, Online: true}}
		f.send(zoneInput{Op: "stations", ID: "ws01", Stations: &rows}, "stations")
		f.restart()
		v := telemetryAdmin(f, "")
		if v.LastOnline != "2023-11-14T22:13:20Z" || v.LastXfer == nil || v.LastXfer.Bytes != 17 || v.Online != row.Online || v.Paused != row.Paused || v.RTTms != nil || v.Version != "" {
			t.Fatal(v)
		}
	}
	rows := []workspace.Station{{Slot: 2, Online: true}}
	f.send(zoneInput{Op: "stations", ID: "ws01", Stations: &rows}, "stations")
	f.restart()
	v := telemetryAdmin(f, "")
	if v.LastOnline != "" || v.LastXfer != nil || v.Paired {
		t.Fatal(v)
	}
}

func TestStationPolicyNoCrossSlotRefresh(t *testing.T) {
	f := collectionStart(t, false)
	v := telemetryAdmin(f, policyReading)
	f.z.now = f.z.now.Add(2 * time.Minute)
	f.z.captureStation("ws01", 2, &proto.PcStatus{Online: true, Version: "0.40.0"})
	for _, o := range f.z.telemetry["ws01"].Slots {
		seen := workspace.ReadTelemetrySeen(o.Seen)
		if o.Slot == 1 && seen.LastOnline != v.LastOnline || o.Slot == 2 && seen.LastOnline != f.z.now.Format(time.RFC3339) {
			t.Fatal(o.Slot, seen)
		}
	}
}

func TestStationPolicyDeadlineAndObservation(t *testing.T) {
	f := collectionStart(t, false)
	policyAdmin(f, "renew", "ws01", `{"slot":1,"days":1}`)
	first := telemetryAdmin(f, policyReading)
	f.send(zoneInput{Op: "advance", Mode: "offline", Days: 1}, "advanced")
	for range 2 {
		f.restart()
		v := telemetryAdmin(f, "")
		if v.Online || !v.Stations[0].Expired || len(v.Effective) != 0 || v.LastOnline != first.LastOnline || !reflect.DeepEqual(v.LastXfer, first.LastXfer) || v.RTTms != nil {
			t.Fatal(v)
		}
		p, err := f.z.pcInventory(zoneInput{Op: "pc-stations"})
		if err != nil || p.Stations[0].Online || !p.Stations[0].Expired {
			t.Fatal(p, err)
		}
	}
	v := telemetryAdmin(f, policyReading)
	if !v.Online || !v.Stations[0].Expired || len(v.Effective) != 0 {
		t.Fatal(v)
	}
	f.restart()
	p, err := f.z.pcInventory(zoneInput{Op: "pc-stations"})
	if err != nil || !p.Stations[0].Online || !p.Stations[0].Expired || len(p.status(p.Stations[0]).Effective) > 0 {
		t.Fatal(p, err)
	}
	if _, e := f.z.manager.RouteStation("ws02", "ws01", 1); e == nil {
		t.Fatal("new observation granted a job")
	}
	policyAdmin(f, "renew", "ws01", `{"slot":1,"days":0}`)
	if _, e := f.z.manager.RouteStation("ws02", "ws01", 1); e != nil {
		t.Fatal(e)
	}
}

func TestStationPolicyOldPrefix(t *testing.T) {
	f := collectionStart(t, false)
	f.z.legacyStationPolicy = true
	policyAdmin(f, "stations", "ws01", `{"labels":{"2":""}}`)
	policyAdmin(f, "renew", "ws01", `{"slot":2,"days":1}`)
	get := func() map[int]string {
		return policyAdmin(f, "stations", "ws01", `{"labels":{}}`)["data"].(workspace.StationSettings).Labels
	}
	if _, has := get()[2]; has {
		t.Fatal("old label changed")
	}
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 16
	}
	f.restart()
	if v, has := get()[2]; !has || v != "" {
		t.Fatal(v, has)
	}
	modeRequest(f, "ws02", "manual")
	f.restart()
	f.z.history.Events[len(f.z.history.Events)-1].Revision = 16
	if _, e := restoreZones(t.Context(), f.send(zoneInput{Op: "checkpoint"}, "checkpoint")["snapshot"].([]byte)); e == nil {
		t.Fatal("accepted revision downgrade")
	}
}
