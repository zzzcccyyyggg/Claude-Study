package main

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

func TestZoneAutoRecoveryReserve(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(collectionMsg("unknown"), "forward")["id"].(string)
	dispatchFrame(f, id, "open", "list", "")
	fence := f.send(dispatchMsg("fixed", "@claude 另一个任务"), "forward")["id"].(string)
	s, e := wxbridge.OpenStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if e = f.z.save(s, fence); e != nil {
		t.Fatal(e)
	}
	read := func() []byte {
		b, e := s.ReadBytes("session.json")
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	before := read()
	h := f.z.history
	h.Events = make([]zoneRecord, historyCount-1)
	if !f.z.roomForRecovery("") || !errors.Is(f.z.save(s, fence), errHistoryCapacity) {
		t.Fatal("separate recovery slots")
	}
	h.Events = append(h.Events, zoneRecord{})
	if !errors.Is(f.z.save(s, ""), errHistoryCapacity) {
		t.Fatal("missing recovery slot")
	}
	h.Events = nil
	h.used = historyLimit - 256
	if !errors.Is(f.z.save(s, ""), errHistoryCapacity) || !bytes.Equal(before, read()) {
		t.Fatal("overwrote recoverable history")
	}
}

func TestZoneAutoRecoverySeparateFences(t *testing.T) {
	f := collectionStart(t, false)
	unknown := f.send(dispatchMsg("u", "@claude 发送过程中的请求"), "forward")["id"].(string)
	dispatchFrame(f, unknown, "open", "list", "")
	fixed := f.send(collectionMsg("fixed"), "forward")["id"].(string)
	dispatchSend(f, fixed, false)
	if !f.z.turns[fixed].canCompute {
		t.Fatal("missing compute handoff")
	}
	restartUncertain(f, fixed)
	for _, want := range []struct{ id, reason string }{{fixed, "执行结果未知"}, {unknown, "无法确认"}} {
		got := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
		if got["request"] != want.id || !strings.Contains(fmt.Sprint(got["parts"]), want.reason) {
			t.Fatal(got)
		}
		ack := zoneInput{Op: "ack", ID: got["id"].(string)}
		f.send(ack, "ack")
		f.reject(ack)
	}
	f.restart()
	f.reject(zoneInput{Op: "dispatch-peek"})
	if len(f.z.turns) != 0 || len(f.z.slots) != 0 {
		t.Fatal("stale request or station replay")
	}
}

func TestZoneAutoRecoveryAllRoutes(t *testing.T) {
	for _, retire := range []bool{true, false} {
		t.Run(fmt.Sprintf("retire=%v", retire), func(t *testing.T) {
			f := collectionStart(t, true)
			f.create(`{"name":"工作甲"}`, "ws01")
			f.create(`{"name":"通讯甲","role":"comm","target":"ws01"}`, "ws02")
			a := f.send(collectionMsg("same-id"), "forward")["id"].(string)
			dispatchFrame(f, a, "open", "list", "")
			f.panel("POST", "/ws02/stop", "", 200)
			f.create(`{"name":"工作乙"}`, "ws03")
			f.create(`{"name":"通讯乙","role":"comm","target":"ws03"}`, "ws04")
			b := f.send(collectionMsg("same-id"), "forward")["id"].(string)
			dispatchFrame(f, b, "open", "list", "")
			if retire {
				f.panel("POST", "/ws04/destroy", `{"name":"通讯乙","deleteHome":true}`, 200)
			}
			restartUncertain(f, "")
			if retire {
				f.status("", "", 0, false)
			} else {
				f.status("ws03", "ws04", 1, true)
				out := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
				if out["request"] != b {
					t.Fatal(out)
				}
				f.confirm(out)
				f.panel("POST", "/ws04/stop", "", 200)
			}
			f.panel("POST", "/ws02/start", "", 200)
			f.status("ws01", "ws02", 1, true)
			out := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
			if out["request"] != a || a == b {
				t.Fatal(out)
			}
			f.confirm(out)
			f.restart()
			f.reject(zoneInput{Op: "dispatch-peek"})
		})
	}
}

// The second load must replay the recorded recovery without creating one.
func restartUncertain(f *collectionFlow, fence string) {
	t := f.t
	t.Helper()
	s, e := wxbridge.OpenStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if e = f.z.save(s, fence); e != nil {
		t.Fatal(e)
	}
	n := len(f.z.history.Events)
	if fence != "" {
		n++
	}
	var first []byte
	for k := 0; k < 2; k++ {
		next, e := loadStoredHost(t.Context(), s, false, f.z.history.Empty)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(next.close)
		if next.comm != f.z.comm || next.work != f.z.work || !next.now.Equal(f.z.now) {
			t.Fatal("selection or clock changed")
		}
		f.z = next
		h := next.history.Events
		if len(h) != n+1 || h[n].Request.Op != "auto-recover" || !h[n].Dispatch {
			t.Fatal("missing or duplicate recovery")
		}
		raw, e := s.ReadBytes("session.json")
		if e != nil {
			t.Fatal(e)
		}
		if k == 1 && !bytes.Equal(raw, first) {
			t.Fatal("repeat recovery rewrote the session")
		}
		first = raw
	}
	f.reject(zoneInput{Op: "auto-recover"})
}

func TestZoneAutoRecoveryKeepsOtherPhases(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprintf("retry=%v", lost), func(t *testing.T) {
			f := collectionStart(t, false)
			unknown := f.send(dispatchMsg("u", "@claude 可能已经提交"), "forward")["id"].(string)
			early := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
			dispatchFrame(f, unknown, "open", "list", "")
			queued := f.send(dispatchMsg("q", "@claude 等待处理"), "forward")["id"].(string)
			accepted := f.send(collectionMsg("accepted"), "forward")["id"].(string)
			dispatchSend(f, accepted, lost)
			before, _ := f.z.queue.Progress(accepted)
			f.restart()
			if p, ok := f.z.queue.Progress(unknown); !ok || p.Phase != "sending" || p.RetryID != "" {
				t.Fatal(p)
			}
			restartUncertain(f, "")
			f.reject(zoneInput{Op: "ack", ID: early["id"].(string)})
			if p, ok := f.z.queue.Progress(accepted); !ok || p != before || (p.RetryID != "") != lost {
				t.Fatal(p, before)
			}
			if !f.z.queue.Ready(queued) {
				t.Fatal("unsubmitted request no longer ready")
			}
			f.reject(zoneInput{Op: "act", ID: unknown, Answer: "不能重发"})
			note := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
			if note["request"] != queued || note["kind"] != "queued" {
				t.Fatal(note)
			}
			result := f.send(zoneInput{Op: "peek"}, "outbox")
			if result["request"] != unknown || !strings.Contains(fmt.Sprint(result["parts"]), "无法确认") {
				t.Fatal(result)
			}
			f.confirm(result)
			f.restart()
			f.reject(zoneInput{Op: "peek"})
			f.send(zoneInput{Op: "act", ID: queued, Answer: "后续任务"}, "completed")
		})
	}
}
