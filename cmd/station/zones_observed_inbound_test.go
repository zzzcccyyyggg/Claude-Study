package main

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"wscompute/wxbridge"
)

func TestObservedIncomingDrop(t *testing.T) {
	for _, mode := range []string{"no-at", "paused", "not-member", "no-sender"} {
		t.Run(mode, func(t *testing.T) {
			f := collectionStart(t, false)
			f.view("主控", "旧私聊")
			f.view("项目组(3)", "旧群聊")
			if !f.z.dispatch.lastIn.IsZero() {
				t.Fatal("baseline counted as a read")
			}
			screen := loopView("项目组(3)", "旧群聊", "普通发言")
			switch mode {
			case "paused":
				f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "mode")
				screen = loopView("主控", "旧私聊", "普通发言")
			case "not-member":
				screen.Rows[1].Sender = "未登记"
			case "no-sender":
				screen.Rows[1].Sender = ""
			}
			result := f.tick(bridgeTickInput{Screen: screen, ElapsedMS: 11000})
			items := result["items"].([]row)
			if mode == "not-member" {
				if len(items) != 0 {
					t.Fatal("unlisted sender acquired a receipt", items)
				}
			} else {
				reason := mode
				if mode == "no-sender" {
					reason = "not-member"
				}
				if len(items) != 1 || items[0]["action"] != "drop" || items[0]["reason"] != reason || items[0]["text"] != nil || items[0]["to"] != nil {
					t.Fatal("unexpected reply or routing", items)
				}
			}
			status := f.send(zoneInput{Op: "bridge-status"}, "bridge-status")
			if status["last_in"] != int64(1700000011) || !f.z.dispatch.lastIn.Equal(f.z.now) {
				t.Fatal("stale last_in", status["last_in"], result["items"])
			}
			pair := row{"last_in": status["last_in"], "sent": f.z.sendCount(), "queued": len(f.z.queue.Pending())}
			if mode == "no-at" || mode == "paused" {
				pair["action"], pair["reason"] = items[0]["action"], items[0]["reason"]
			}
			t.Logf("observed-pair %s", nativeJSON(pair))
			f.restart()
			again := f.tick(bridgeTickInput{Screen: screen, ElapsedMS: 11000})
			if len(again["items"].([]row)) != 0 || f.z.loop.status["last_in"] != status["last_in"] ||
				len(f.z.turns) != 0 || len(f.z.queue.Pending()) != 0 || len(f.z.dispatch.notes) != 0 {
				t.Fatal("repeated a read or forwarded a dropped bubble", again)
			}
		})
	}
}

func TestObservedIncomingDropClock(t *testing.T) {
	f := collectionStart(t, false)
	frames := noticeClockFrames(false)
	for _, in := range frames[:3] {
		f.tick(in)
	}
	if f.z.dispatch.lastIn.Unix() != 1700000000 || f.z.sendCount() != 1 {
		t.Fatal("first no-text read was lost")
	}
	f.tick(bridgeTickInput{Screen: frames[4].Screen, Moving: true, ElapsedMS: 44000})
	if f.z.dispatch.lastIn.Unix() != 1700000000 {
		t.Fatal("motion counted as a read")
	}
	f.restart()
	checkNoticeClock(t, f.tick(bridgeTickInput{Screen: frames[4].Screen, ElapsedMS: 11000}), false)
	if f.z.loop.status["last_in"] != int64(1700000055) || f.z.sendCount() != 1 || len(f.z.turns) != 0 {
		t.Fatal("throttled no-text bubble did not use stable read time", f.z.loop.status)
	}
	f.restart()
	last := f.z.dispatch.lastIn
	own := loopView("主控", "", "定位行", "", "右侧答复")
	own.Rows[1].Side, own.Rows[3].Side = "R", "R"
	if got := f.tick(bridgeTickInput{Screen: own, ElapsedMS: 12000}); len(got["items"].([]row)) != 0 || !f.z.dispatch.lastIn.Equal(last) {
		t.Fatal("right-hand bubble counted as input", got)
	}
}

func TestObservedIncomingDropDirect(t *testing.T) {
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "mode")
	q := collectionMsg("observed")
	if got := f.send(q, "drop"); got["reason"] != "paused" || !f.z.dispatch.lastIn.Equal(f.z.now) {
		t.Fatal(got)
	}
	last := f.z.dispatch.lastIn
	f.restart()
	f.tick(bridgeTickInput{ElapsedMS: 12000})
	for _, change := range []struct {
		reason string
		update func(*wxbridge.Event)
	}{
		{"duplicate", func(e *wxbridge.Event) {}},
		{"own", func(e *wxbridge.Event) { e.Side = "R" }},
		{"unknown-peer", func(e *wxbridge.Event) { e.Title = "无此联系人" }},
	} {
		e := *q.Message
		change.update(&e)
		if r := f.send(zoneInput{Op: "message", Message: &e}, "drop"); r["reason"] != change.reason || !f.z.dispatch.lastIn.Equal(last) {
			t.Fatal("invalid or duplicate observation", r)
		}
	}
	f.restart()
	if !f.z.dispatch.lastIn.Equal(last) || len(f.z.turns) != 0 || f.z.sendCount() != 0 {
		t.Fatal("direct observation changed on restart")
	}
}

// Captured on revision 41 before changing the clock or archive logic.
// The same inputs also have identical receipts on revisions 39 and 40.
func TestObservedIncomingDropOldHistory(t *testing.T) {
	for _, rev := range []uint8{39, 40, 41} {
		for _, mode := range []string{"missing", "group", "manual"} {
			t.Run(fmt.Sprintf("v%d/%s", rev, mode), func(t *testing.T) {
				h := &zoneHistory{Version: 1, Epoch: time.Unix(1700000000, 0).UTC()}
				add := func(q zoneInput, hash string) {
					rec := recordedConnectionV9(t, q, hash)
					rec.Revision = rev
					h.Events = append(h.Events, rec)
				}
				if mode == "missing" {
					peek := zoneInput{Op: "dispatch-peek"}
					wrong := zoneInput{Op: "drain", ID: "notice-out-0-3", Delivery: []wxbridge.ChatEvidence{{Title: "其他会话"}}}
					add(collectionMsg("missing-output"), "77381e286fa961f00ceb105bf5851937d0f6b920c33c20d1fea7843eb5a2fb06")
					add(zoneInput{Op: "act", ID: "req-000000000002", Answer: "已整理 data/transfer/out/日报.txt"}, "0bb20721b0ed39052bf7dd351b07f45f25905b94955982555e1d57d1b20eb531")
					add(peek, "6c4027fb5ba9eacb2a044b337cad8bcea52a0773924ae5073b78bab47bee3117")
					add(zoneInput{Op: "ack", ID: "out-000000000003"}, "e40218e7b078a9a5bc2ca508eb62da699c82a4557a8c878521f51bb26e6204cf")
					add(peek, "cce7f0a43b46b153983b8d1fa0ef17ac5c18291b7ca0f7bcfb64d00bee1d70b4")
					add(wrong, "2544f9f299e621ebdc649fef3e98ff8a794ac30b3135748d968e2c00cd8d3ad9")
					add(wrong, "0f2eaf92ffb58027a1ba2c8cdcdbad1434d587fe779e287995380247443a06df")
				} else {
					add(zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{Screen: loopView("主控", "旧私聊")}}, "06d3eaba665e760ded681fd5ee75f815c8b58aeae5b5ac04b59cc15e3d70b8e6")
					add(zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{Screen: loopView("项目组(3)", "旧群聊")}}, "5a82816106346d32a6653cf74d7c972792378b20c81913d6cef9255b57fcd0f3")
					if mode == "group" {
						add(zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{Screen: loopView("项目组(3)", "旧群聊", "普通发言"), ElapsedMS: 11000}}, "335a3440673a427c2bdec9c1fb5726eac3794ec2a5b9d1ef0b8ef9ec04eb0b24")
					} else {
						add(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "dfdfd15127380fb2e7da0e17823d589d67be27b2099fd26b01217f0f7b99a143")
						add(zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{Screen: loopView("主控", "旧私聊", "普通发言"), ElapsedMS: 11000}}, "317d29d4180b1feb06d24954ad9f9bed4f11a57b65c92def4bc1528e58a8153b")
					}
				}
				old, err := replayConnectionHistory(t, h)
				if err != nil {
					t.Fatal(err)
				}
				old.restart()
				if old.z.unsentCount() != 0 || len(old.z.dispatch.notes) != 0 || mode != "missing" && old.z.loop.status["last_in"] != int64(0) {
					t.Fatal("old failure or read was retroactively changed")
				}
				n := len(h.Events) - 1
				last := h.Events[n].Request
				h.Events = h.Events[:n]
				prefix := nativeJSON(h.Events)
				f, err := replayConnectionHistory(t, h)
				if err != nil {
					t.Fatal(err)
				}
				if mode == "missing" {
					expectDrain(f, last, "failed", true, 0)
				} else {
					f.send(last, "bridge-tick")
				}
				f.restart()
				history := f.z.history
				if !bytes.Equal(prefix, nativeJSON(history.Events[:n])) || history.Events[n].Revision != zoneRevision {
					t.Fatal("rewrote history or failed to upgrade")
				}
				if mode == "missing" {
					if f.z.unsentCount() != 1 || len(f.z.dispatch.notes) != 1 {
						t.Fatal("new second failure used old delivery rules")
					}
				} else if f.z.loop.status["last_in"] != int64(1700000011) {
					t.Fatal("new read used old clock")
				}
				f.tick(bridgeTickInput{})
				history.Events[n+1].Revision = rev
				if _, err := replayConnectionHistory(t, history); err == nil {
					t.Fatal("accepted downgrade after revision 42")
				}
			})
		}
	}
}
