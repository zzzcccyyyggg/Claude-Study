package main

import (
	"testing"
	"wscompute/wxbridge"
)

func diagnosticEvent(op string, running bool) zoneInput {
	return zoneInput{Op: "yield", Yield: &wxbridge.YieldEvent{Op: op, Owner: "diagnostic", Running: running}}
}

func TestZoneYieldSwitchAndRelease(t *testing.T) {
	f := collectionStart(t, false)
	_, reply := f.pending("ws01", "ws02", "等待诊断结束")
	held := f.send(diagnosticEvent("hold", false), "yield")["state"].(wxbridge.YieldState)
	if !held.Blocked || held.Phase != "diag" || f.z.ingressReady() {
		t.Fatal(held)
	}
	f.reject(zoneInput{Op: "ack", ID: reply["id"].(string)})
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"另一个通讯区","role":"comm","target":"ws01"}`, "ws03")
	f.send(collectionMsg("other"), "forward")
	f.panel("POST", "/ws03/stop", "", 200)
	f.panel("POST", "/ws02/start", "", 200)
	f.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
	f.restart()
	f.reject(zoneInput{Op: "yield", Yield: &wxbridge.YieldEvent{Op: "release", Owner: "wrong"}})
	if got := f.send(collectionMsg("next"), "drop"); got["reason"] != "unavailable" {
		t.Fatal(got)
	}
	f.reject(zoneInput{Op: "peek"})
	state := f.send(diagnosticEvent("release", false), "yield")["state"].(wxbridge.YieldState)
	if state.Blocked || !f.z.ingressReady() {
		t.Fatal(state)
	}
	f.confirm(reply)
	f.send(collectionMsg("next"), "forward")
	f.restart()
	f.status("ws01", "ws02", 1, true)
	f.send(collectionMsg("post-restart"), "forward")
}

func TestZoneYieldConfigAndTimeout(t *testing.T) {
	for _, op := range []string{"release", "abandon", "poll"} {
		t.Run(op, func(t *testing.T) {
			f := collectionStart(t, false)
			f.send(diagnosticEvent("hold", true), "yield")
			f.panel("POST", "/ws02/components", `{"component":"wxbridge","on":false}`, 200)
			f.panel("POST", "/ws02/components", `{"component":"wxbridge","on":true}`, 200)
			if f.z.ingressReady() {
				t.Fatal("component update released diagnostic")
			}
			want := "idle"
			if op == "poll" {
				f.send(zoneInput{Op: "advance", Seconds: 24}, "flushed")
				waiting := f.send(diagnosticEvent("poll", true), "yield")["state"].(wxbridge.YieldState)
				if !waiting.Blocked || waiting.Phase != "final-wait" {
					t.Fatal(waiting)
				}
				f.send(zoneInput{Op: "advance", Seconds: 1}, "flushed")
				want = "timeout"
			}
			state := f.send(diagnosticEvent(op, true), "yield")["state"].(wxbridge.YieldState)
			if state.Blocked || state.Phase != want || !f.z.ingressReady() {
				t.Fatal(state)
			}
			f.send(collectionMsg("after-"+op), "forward")
		})
	}
}

func TestZoneYieldRespectsManualAndGrants(t *testing.T) {
	f := collectionStart(t, false)
	_, reply := f.pending("ws01", "ws02", "切换后答复")
	f.send(diagnosticEvent("hold", false), "yield")
	f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "mode")
	f.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
	f.send(diagnosticEvent("release", false), "yield")
	if f.z.wechat.Mode() != "manual" {
		t.Fatal("manual mode cleared")
	}
	f.send(collectionMsg("while-manual"), "drop")
	f.reject(zoneInput{Op: "ack", ID: reply["id"].(string)})
	f.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 2}, "mode")
	f.send(diagnosticEvent("hold", false), "yield")
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	f.send(diagnosticEvent("release", false), "yield")
	if f.z.ingressReady() {
		t.Fatal("re-enabled revoked link")
	}
	f.reject(zoneInput{Op: "peek"})
	f.send(collectionMsg("denied"), "drop")
	f.send(zoneInput{Op: "link"}, "linked")
	f.send(diagnosticEvent("hold", false), "yield")
	f.panel("POST", "/ws02/components", `{"component":"desktop","on":false}`, 200)
	f.send(diagnosticEvent("abandon", false), "yield")
	if f.z.ingressReady() {
		t.Fatal("desktop disabled")
	}
	f.reject(zoneInput{Op: "peek"})
	f.send(collectionMsg("denied"), "drop")
	f.panel("POST", "/ws02/components", `{"component":"desktop","on":true}`, 200)
	f.confirm(reply)
	f.send(collectionMsg("denied"), "forward")
}

func TestZoneYieldBufferedIngress(t *testing.T) {
	f := startZoneFlow(t)
	f.message("buffer", wxbridge.Event{ID: "pending", Title: "主控", Side: "L", Attachment: &wxbridge.Attachment{Name: "待处理.txt", Data: []byte("sample")}})
	f.private("buffer", "caption", "@codex 接收附件")
	f.step("yield", diagnosticEvent("hold", false))
	checkBlocked := func() {
		t.Helper()
		// Check the bridge as well as the outer event guard. A route
		// refresh must not accidentally reopen the internal batch queue.
		if f.z.ingressReady() || len(f.z.wechat.Flush(f.z.now, true)) != 0 {
			t.Fatal("bridge was ready during diagnostic hold")
		}
	}
	checkBlocked()
	f.step("zone-stopped", zoneInput{Op: "zone-stop", Zone: "work"})
	f.step("zone-started", zoneInput{Op: "zone-start", Zone: "work"})
	checkBlocked()
	f.step("unlinked", zoneInput{Op: "unlink"})
	f.step("linked", zoneInput{Op: "link"})
	checkBlocked()
	if rows := f.advance(5); len(rows) != 0 {
		t.Fatal(rows)
	}
	f.step("yield", diagnosticEvent("release", false))
	if rows := f.advance(1); len(rows) != 1 || rows[0]["action"] != "forward" || rows[0]["attachments"] != 1 {
		t.Fatal(rows)
	}
	if rows := f.advance(3); len(rows) != 0 {
		t.Fatal("repeated buffered batch", rows)
	}
}
