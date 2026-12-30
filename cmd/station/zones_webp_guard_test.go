package main

import (
	"encoding/hex"
	"testing"
)

func TestWebPGuardReplay(t *testing.T) {
	data, err := hex.DecodeString("5249464614000000574542505650384c080000002f024000102f4024")
	if err != nil {
		t.Fatal(err)
	}
	f := collectionStart(t, false)
	f.z.wechat.SetLegacyFiles(true)
	f.send(inboundMsg("before", "first.webp", string(data), 0), "buffer")
	f.z.wechat.SetLegacyFiles(false)
	events := f.z.history.Events
	events[len(events)-1].Revision = 13
	f.restart()
	if got := f.send(inboundMsg("after", "second.webp", string(data), 0), "reply"); got["reason"] != "image" {
		t.Fatal(got)
	}
	f.restart()
}

func TestWebPGuardPendingTransition(t *testing.T) {
	f := collectionStart(t, false)
	f.z.outbound.SetLegacyFiles(true)
	f.send(directoryPut("old.GİF", "GIF89a"), "workspace-output")
	scanOutputs(f, 2)
	q := zoneInput{Op: "dispatch-peek"}
	previous := f.send(q, "notice")
	if previous["attachment"] == nil {
		t.Fatal("expected a pending legacy file", previous)
	}
	f.z.outbound.SetLegacyFiles(false)
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 13
	}
	count := len(f.z.history.Events)
	f.restart()
	blocked := f.send(q, "notice")
	if blocked["kind"] != "delivery-issue" || blocked["attachment"] != nil || blocked["id"] == previous["id"] {
		t.Fatal(blocked)
	}
	f.reject(zoneInput{Op: "ack", ID: previous["id"].(string)})
	outputState(f, "old.GİF", "held")
	f.restart()
	r := f.send(q, "notice")
	if r["id"] != blocked["id"] || r["attachment"] != nil {
		t.Fatal("issue duplicated after restart", r)
	}
	f.send(zoneInput{Op: "ack", ID: r["id"].(string)}, "ack")
	f.restart()
	f.reject(q)
	// An event cannot revert to the old classifier after a new event.
	if len(f.z.history.Events) < count+2 {
		t.Fatal("no transition in history")
	}
	f.z.history.Events[len(f.z.history.Events)-1].Revision = 13
	checkpoint, err := f.z.history.checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	if restored, err := restoreZones(t.Context(), checkpoint["snapshot"].([]byte)); err == nil {
		restored.close()
		t.Fatal("revision rollback accepted")
	}
}
