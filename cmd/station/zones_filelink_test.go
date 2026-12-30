package main

import (
	"encoding/hex"
	"testing"
	"time"

	"wscompute/workspace"
)

func zoneFileLinkInput(operation string) zoneInput {
	return zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"filelink", operation, "ws02"}}}
}

func checkZoneFileLink(f *collectionFlow, operation string, enabled, keyed bool) {
	f.t.Helper()
	reply := f.send(zoneFileLinkInput(operation), "admin")
	state, ok := reply["data"].(workspace.Record)
	want := workspace.Xfer{Enabled: enabled, Keyed: keyed}
	if reply["ok"] != true || !ok || state.Xfer == nil || *state.Xfer != want || (f.z.manager.AuthorizeFiles("ws02", "ws01") == nil) != keyed {
		f.t.Fatalf("filelink %s: got %v, want %v", operation, state.Xfer, want)
	}
}

// Re-enabling between receipt and the caption must not invalidate the files
// associated with the original peer. Also check both cold-import paths.
func TestZoneFileLinkPendingUpload(t *testing.T) {
	f := collectionStart(t, false)
	f.send(inboundMsg("original", "核对.txt", "hello", 0), "buffer")
	checkZoneFileLink(f, "add", true, true)
	f.restart()
	checkZoneFileLink(f, "add", true, true)
	for _, g := range []*collectionFlow{hostCycle(t, f, true), hostCycle(t, f, false), f} {
		g.restart()
		if err := g.z.manager.AuthorizeFiles("ws02", "ws01"); err != nil {
			t.Fatal(err)
		}
		g.send(dispatchMsg("caption", "@codex 请核对"), "buffer")
		rows := g.inFlush(4)
		if len(rows) != 1 || rows[0]["body"] != "请核对 data/transfer/in/核对.txt" || rows[0]["uploaded"] != 1 {
			t.Fatal(rows)
		}
		g.restart()
	}
}

func TestZoneFileLinkRemoveAdd(t *testing.T) {
	f := collectionStart(t, false)
	checkZoneFileLink(f, "remove", false, false)
	checkZoneFileLink(f, "add", true, false)
	f.restart()
	checkZoneFileLink(f, "add", true, false)
	if f.z.manager.Authorize("ws02", "ws01") != nil {
		t.Fatal("text authorization lost")
	}
	checkZoneFileLink(f, "key", true, true)
	f.restart()
	checkZoneFileLink(f, "add", true, true)
	checkZoneFileLink(f, "remove", false, false)
	f.restart()
	if f.z.manager.AuthorizeFiles("ws02", "ws01") == nil {
		t.Fatal("revocation lost")
	}
}

// Recorded from ef1c86e. The first event on a fully provisioned communication
// workspace used to clear its readiness observation. Never reinterpret it.
func TestZoneFileLinkRevision12(t *testing.T) {
	h := &zoneHistory{Version: 1, Epoch: time.Unix(1700000000, 0).UTC()}
	for _, entry := range []struct{ op, hash string }{
		{"add", "ef1ea3670995fec1085f3b9b7f199228f46339c53212c02499f194ca154f5d24"},
		{"key", "0e1c74b90aad14fea301fa7dd15b4b53108a41eaf51634fcb3bab61b9a5a858f"},
		{"remove", "93a59c3b8f9c963eaf5612c4c8d83f4ea9525c871ee18f2dace40141cdc44731"},
	} {
		sum, e := hex.DecodeString(entry.hash)
		if e != nil || len(sum) != 32 {
			t.Fatal(e)
		}
		h.Events = append(h.Events, zoneRecord{Dispatch: true, Revision: 12, Request: zoneFileLinkInput(entry.op), Result: [32]byte(sum)})
	}
	for i := 1; i <= len(h.Events); i++ {
		hist := *h
		hist.Events = append([]zoneRecord{}, h.Events[:i]...)
		f, e := replayConnectionHistory(t, &hist)
		if e != nil {
			t.Fatal(i, e)
		}
		wasKeyed := i == 2
		if (f.z.manager.AuthorizeFiles("ws02", "ws01") == nil) != wasKeyed {
			t.Fatal("old state", i)
		}
		checkZoneFileLink(f, "add", true, wasKeyed)
		f.restart()
		if len(f.z.history.Events) != i+1 || f.z.history.Events[i-1].Revision != 12 || f.z.history.Events[i].Revision != zoneRevision {
			t.Fatal("wrong event versions")
		}
		if (f.z.manager.AuthorizeFiles("ws02", "ws01") == nil) != wasKeyed {
			t.Fatal("mixed state", i)
		}
	}
}
