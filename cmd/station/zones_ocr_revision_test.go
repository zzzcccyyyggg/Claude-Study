package main

import (
	"bytes"
	"encoding/hex"
	"slices"
	"testing"
	"time"

	"wscompute/wxbridge"
)

// Synthetic -offline-zones-log receipts captured from 9ddd841 (revision 23).
// In that build the OCR prompt was inline only. Even a group confirmation
// enqueued just the group's early acknowledgement.
func ocrHistory23(t *testing.T, group bool) *zoneHistory {
	t.Helper()
	q := assistMessage("ocr", "")
	q.Message.OCR = "等确认"
	hashes := []string{
		"39fd66c09cad2684c21339d8a87eb3fd40f30071a1e2fd760380eafe7058c883",
		"fd79e4a5278a9a7757a5303dcb64b90fd34c9aa68e9699f079a0bc82302cc4e4",
		"fbf986a1ee628c01a3bb258c00e560b8aa8b0244f48710d1b85bf888790bbb1f",
	}
	if group {
		q.Message = &wxbridge.Event{ID: "g1", Title: "项目组(3)", Side: "L", Sender: "张三", OCR: "@助手 原文", Notified: "@助手 原文"}
		hashes = []string{
			"5de06dfc479a6571a4c69f4045ab7bcc441f09b394d06293cd836fbd6a5df555",
			"be2850e906c46607fa722569665e8c545b9122f5d3b8cbae2b78a8c55538b744",
			"03f8d8391b8809fcfbd6ee3d2eab5396de1befa669e80755a099ba685c4d256e",
		}
	}
	h := &zoneHistory{Version: 1, QueueClock: true, Epoch: time.Unix(1700000000, 0).UTC()}
	for i, input := range []zoneInput{q, assistMessage("ok", "/确认"), {Op: "dispatch-peek"}} {
		body, e := hex.DecodeString(hashes[i])
		if e != nil || len(body) != 32 {
			t.Fatal("bad v23 fixture")
		}
		h.Events = append(h.Events, zoneRecord{Dispatch: true, Revision: 23, Request: input, Result: [32]byte(body)})
	}
	return h
}

func TestOCRRevisionLegacy(t *testing.T) {
	for _, group := range []bool{false, true} {
		h := ocrHistory23(t, group)
		before := nativeJSON(h.Events)
		f, err := replayConnectionHistory(t, h)
		if err != nil {
			t.Fatal(err)
		}
		if f.z.legacyV23 || f.z.sendCount() != 1 || !bytes.Equal(before, nativeJSON(f.z.history.Events)) {
			t.Fatal("v23 replay changed the original receipt or backfilled a notification")
		}
		target := "主控"
		if group {
			target = "项目组"
		}
		ack := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
		if ack["kind"] != "ack" || ack["to"] != target {
			t.Fatal(ack)
		}
		f.send(zoneInput{Op: "ack", ID: ack["id"].(string)}, "ack")
		f.restart()
		f.reject(zoneInput{Op: "dispatch-peek"})
		if !bytes.Equal(before, nativeJSON(f.z.history.Events[:3])) || f.z.history.Events[3].Revision != zoneRevision {
			t.Fatal("upgrade rewrote the v23 prefix")
		}
		h.Events[1].Result[0] ^= 1
		if _, err := replayConnectionHistory(t, h); err == nil {
			t.Fatal("accepted a changed historical receipt")
		}
	}
}

func TestOCRRevisionPendingGroup(t *testing.T) {
	h := ocrHistory23(t, true)
	h.Events = h.Events[:1]
	f, err := replayConnectionHistory(t, h)
	if err != nil {
		t.Fatal(err)
	}
	f.reject(zoneInput{Op: "dispatch-peek"})
	sent := f.send(assistMessage("ok", "/确认"), "forward")
	if sent["body"] != "张三：原文" || sent["to"] != "主控" || f.z.sendCount() != 2 {
		t.Fatal(sent)
	}
	f.restart()
	for _, item := range []struct{ kind, to string }{{"ack", "项目组"}, {"confirm-sent", "主控"}} {
		note := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
		if note["kind"] != item.kind || note["to"] != item.to {
			t.Fatal(note)
		}
		if item.kind == "confirm-sent" && !slices.Equal(note["parts"].([]string), []string{sent["text"].(string)}) {
			t.Fatal("confirmation text mismatch")
		}
		f.send(zoneInput{Op: "ack", ID: note["id"].(string)}, "ack")
		f.restart()
	}
	f.reject(zoneInput{Op: "dispatch-peek"})
	records := f.z.history.Events
	if records[0].Revision != 23 || records[1].Revision != zoneRevision || records[1].Revision < 24 {
		t.Fatal("wrong revision transition")
	}
	records[len(records)-1].Revision = 23
	if _, e := replayConnectionHistory(t, f.z.history); e == nil {
		t.Fatal("accepted a v23 event after v24")
	}
}

func TestOCRRevisionSeed(t *testing.T) {
	f := collectionStart(t, false)
	bridge := nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))
	host := hostCycle(t, f, false)
	for _, source := range []*collectionFlow{bridge, host} {
		h := *source.z.history
		if h.SeedRevision != zoneRevision || len(h.Events) != 0 {
			t.Fatal("expected a fresh ordinary directory")
		}
		h.SeedRevision = 23
		for _, group := range []bool{false, true} {
			loaded, err := replayConnectionHistory(t, &h)
			if err != nil || loaded.z.legacyV23 {
				t.Fatal("old seed did not upgrade", err)
			}
			ask := ocrHistory23(t, group).Events[0].Request
			inline := loaded.send(ask, "reply")
			loaded.restart()
			note := loaded.send(zoneInput{Op: "dispatch-peek"}, "notice")
			if note["kind"] != "confirm-prompt" || note["to"] != "主控" ||
				!slices.Equal(note["parts"].([]string), []string{inline["text"].(string)}) || loaded.z.sendCount() != 1 {
				t.Fatal("missing or duplicate prompt after a v23 seed", note)
			}
			if loaded.z.history.SeedRevision != 23 || loaded.z.history.Events[0].Revision != zoneRevision {
				t.Fatal("legacy seed overwritten or inherited by new messages")
			}
		}
	}

	// Re-labelling a seed that contains a new confirmation index as v23
	// must not bypass validation, even when there are no events to replay.
	f.send(assistMessage("empty", "/确认"), "reply")
	bridge = nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))
	host = hostCycle(t, f, false)
	for _, source := range []*collectionFlow{bridge, host} {
		h := *source.z.history
		if len(h.Events) != 0 || source.z.sendCount() != 1 {
			t.Fatal("expected a confirmation result in the seed")
		}
		h.SeedRevision = 23
		if _, err := replayConnectionHistory(t, &h); err == nil {
			t.Fatal("v23 seed accepted a v24 confirmation index")
		}
	}
}

func TestOCRRevisionPanelReading(t *testing.T) {
	f, p := activePollPanel(t)
	p.pollStationAt(t.Context(), f.z.now.Add(time.Minute))
	if len(f.z.history.StationPolls) != 1 {
		t.Fatal("missing fixture reading")
	}
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 23
	}
	reading := nativeJSON(f.z.history.StationPolls)
	f.restart()
	f.send(ocrHistory23(t, false).Events[0].Request, "reply")
	f.restart()
	if !bytes.Equal(reading, nativeJSON(f.z.history.StationPolls)) || len(f.z.slots) != 0 {
		t.Fatal("v23 station observation did not survive the upgrade")
	}
}
