package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
	"wscompute/wxbridge"
)

func TestZoneColdRestart(t *testing.T) {
	z, e := newZones()
	if e != nil {
		t.Fatal(e)
	}
	defer z.close()
	z.history = &zoneHistory{Version: 1, Epoch: z.now.UTC()}
	run := func(a *zoneSession, q zoneInput) row {
		t.Helper()
		r, e := a.event(t.Context(), q)
		if e != nil {
			t.Fatal(q.Op, e)
		}
		return r
	}
	step := func(a *zoneSession, msg string) row {
		return run(a, zoneInput{Op: "message", Message: &wxbridge.Event{ID: msg, Side: "L", Text: msg, Title: "主控"}})
	}
	id := step(z, "检查进度")["id"].(string)
	run(z, zoneInput{Op: "act", ID: id, Task: "自检"})
	reply := run(z, zoneInput{Op: "peek"})
	run(z, zoneInput{Op: "unlink"})
	snap := run(z, zoneInput{Op: "checkpoint"})["snapshot"].([]byte)
	recovered, e := restoreZones(t.Context(), snap)
	if e != nil {
		t.Fatal(e)
	}
	defer recovered.close()
	if len(recovered.slots) != 0 {
		t.Fatal("recovery executed a station job")
	}
	if _, e = recovered.event(t.Context(), zoneInput{Op: "peek"}); e == nil {
		t.Fatal("unlinked receipt exposed")
	}
	run(recovered, zoneInput{Op: "link"})
	if rowHash(reply) != rowHash(run(recovered, zoneInput{Op: "peek"})) {
		t.Fatal("receipt changed")
	}
	run(recovered, zoneInput{Op: "ack", ID: reply["id"].(string)})
	if r := step(recovered, "检查进度"); r["action"] != "drop" {
		t.Fatal(r)
	}
	next, e := restoreZones(t.Context(), run(recovered, zoneInput{Op: "checkpoint"})["snapshot"].([]byte))
	if e != nil {
		t.Fatal(e)
	}
	defer next.close()
	if len(next.turns) != 0 || len(next.slots) != 0 {
		t.Fatal("acknowledged work reappeared")
	}
	snap[0] ^= 1
	if _, e := restoreZones(t.Context(), snap); e == nil {
		t.Fatal("accepted damaged snapshot")
	}
}

func TestZoneHistoryLimits(t *testing.T) {
	for _, bad := range []string{`{"op":"resume","snapshot":"YQ=="}`, `{"op":"resume","snapshot":`, `{"op":"resume","snapshot":"#"}`} {
		var replies bytes.Buffer
		piped := bad + "\n" + `{"op":"message","message":{"id":"m","title":"主控","side":"L","text":"检查"}}` + "\n"
		err := runZoneStream(t.Context(), strings.NewReader(piped), &replies, true)
		if err != errRestore || strings.Count(replies.String(), "\n") != 1 || !strings.Contains(replies.String(), `"action":"error"`) {
			t.Fatal("continued after failed cold start", err, replies.String())
		}
	}
	h := &zoneHistory{Version: 1, Epoch: time.Now().UTC()}
	h.append(zoneRecord{Request: zoneInput{Op: "act", ID: "missing", Task: "自检"}})
	result, e := h.checkpoint()
	if e != nil {
		t.Fatal(e)
	}
	if _, e := restoreZones(t.Context(), result["snapshot"].([]byte)); e == nil {
		t.Fatal("accepted inconsistent log")
	}
	for range historyCount {
		h.append(zoneRecord{})
	}
	if _, e := h.checkpoint(); e == nil || len(h.Events) > 0 {
		t.Fatal("unbounded history")
	}
	z, e := newZones()
	if e != nil {
		t.Fatal(e)
	}
	defer z.close()
	if _, e := z.event(t.Context(), zoneInput{Op: "checkpoint"}); e == nil {
		t.Fatal("unexpected default transcript")
	}
}
