package main

import (
	"encoding/json"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

func TestVerifiedReplyAcrossRestart(t *testing.T) {
	f := startZoneFlow(t)
	z := f.z
	z.history = &zoneHistory{Version: 1, Epoch: z.now}
	run := func(q zoneInput) row {
		t.Helper()
		r, e := z.event(t.Context(), q)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	msg := &wxbridge.Event{ID: "req", Title: "主控", Side: "L", Text: "检查测试"}
	id := run(zoneInput{Op: "message", Message: msg})["id"].(string)
	run(zoneInput{Op: "act", ID: id, Answer: strings.Repeat("独立分段", 420)})
	r := run(zoneInput{Op: "peek"})
	parts := r["parts"].([]string)
	if len(parts) != 2 {
		t.Fatal(len(parts))
	}
	q := zoneInput{Op: "verify-delivery", ID: r["id"].(string)}
	for _, p := range parts {
		e := wxbridge.ChatEvidence{Title: "主控", Before: []wxbridge.ChatRow{{Side: "L", Text: "测试"}}, Checks: []wxbridge.ChatCheck{{After: []wxbridge.ChatRow{{Side: "L", Text: "测试"}, {Side: "R", Text: p}}}}}
		q.Delivery = append(q.Delivery, e)
	}
	f.refuse(zoneInput{Op: q.Op, ID: q.ID, Delivery: q.Delivery[:1]})
	q.Delivery[1].Title = "其他人"
	rejected := run(q)
	if rejected["action"] != "unconfirmed" || rejected["index"] != 1 || len(z.history.Events) != 3 {
		t.Fatal(rejected)
	}
	if run(zoneInput{Op: "peek"})["id"] != q.ID {
		t.Fatal("lost unconfirmed reply")
	}
	q.Delivery[1].Title = "主控"
	if run(q)["action"] != "ack" {
		t.Fatal("unacknowledged")
	}
	f.refuse(q)
	saved := run(zoneInput{Op: "checkpoint"})["snapshot"].([]byte)
	restored, e := restoreZones(t.Context(), saved)
	if e != nil {
		t.Fatal(e)
	}
	defer restored.close()
	if len(restored.turns) != 0 {
		t.Fatal("verified reply replayed")
	}
}

func TestZoneDiagnosticsLeaveNoHistory(t *testing.T) {
	f := startZoneFlow(t)
	z := f.z
	z.history = &zoneHistory{Version: 1, Epoch: z.now}
	for _, q := range []zoneInput{
		{Op: "diagnose", Diagnostic: &diagRequest{Steps: "459", Mention: "@甲 模拟", Self: "甲", Width: 600, Lines: []string{"Search"}}},
		{Op: "admin", Admin: &adminInput{Argv: []string{"host-status"}, Payload: json.RawMessage(`{}`)}},
		{Op: "admin", Admin: &adminInput{Argv: []string{"host-packages"}, Payload: json.RawMessage(`{"version":"22.04"}`)}},
		{Op: "admin", Admin: &adminInput{Argv: []string{"comm-packages"}, Payload: json.RawMessage(`{}`)}},
	} {
		r, e := z.event(t.Context(), q)
		if e != nil || q.Op == "admin" && r["ok"] != true || q.Op == "diagnose" && r["window"] != "主界面" {
			t.Fatal(r, e)
		}
	}
	if len(z.history.Events) != 0 {
		t.Fatal("stored inspection data")
	}
	f.refuse(zoneInput{Op: "diagnose", Task: "自检", Diagnostic: &diagRequest{Steps: "4"}})
	f.refuse(zoneInput{Op: "diagnose", Diagnostic: &diagRequest{Steps: "0"}})
}
