package main

import (
	"bytes"
	"encoding/hex"
	"slices"
	"testing"
)

// Recorded at f605049 from a queued native request before any adaptation.
// Keep the historical dispatch and its answer independent of current code.
func submittedTextHistory34(t *testing.T) []zoneRecord {
	t.Helper()
	events := []zoneRecord{
		{Dispatch: true, Revision: 34, Request: tickObservation(t, row{"dispatch": true})},
		{Dispatch: true, Revision: 34, Request: assistCommand("req-000000000002", "核对完毕")},
	}
	for i, digest := range []string{
		"197c02fd74308208dd784c515cb55c5adcec4776fd8b24ad144866af70fd5d2d",
		"cf435067a375a1117afa41cac6fc5a983ca67f60359ef471131217b3acd53ff1",
	} {
		b, err := hex.DecodeString(digest)
		if err != nil || len(b) != 32 {
			t.Fatal("invalid revision 34 digest")
		}
		events[i].Result = [32]byte(b)
	}
	return events
}

// Native queue text may still contain path mentions. The original before
// object holds the actual accepted text, including any engine conversion.
func TestZoneSubmittedTextRevision(t *testing.T) {
	const original = "核对 @合成/表格.txt"
	const adapted = "核对 合成/表格.txt"
	for _, tc := range []struct {
		name     string
		revision uint8
		alias    bool
		before   string
		want     string
	}{
		{"legacy-sent", 34, false, adapted, original},
		{"legacy-queued", 34, false, "", original},
		{"current-sent", 35, false, adapted, adapted},
		{"old-raw-sent", 35, false, original, original},
		{"current-queued", 35, false, "", adapted},
		{"current-alias", 35, true, adapted, adapted},
		{"legacy-alias", 34, true, adapted, ""},
		{"unrelated-prompt", 35, false, "核对 其他/表格.txt", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := collectionStart(t, false)
			key := nativeRoot + "queue/codex.json"
			if tc.alias {
				f.send(turnsRoster("主控", "乙方"), "roster")
				nativeConnection(f, nativeAliasConfig, "")
				f.send(assistMessage("alias", "核对合成内容"), "forward")
				key = nativeRoot + "queue/review.json"
			} else {
				f.send(assistMessage("direct", "@codex 核对合成内容"), "forward")
			}
			if tc.before != "" {
				tickSent(f)
			}
			tree, err := f.z.nativeSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			meta, err := readNativeIndex(tree)
			if err != nil {
				t.Fatal(err)
			}
			records, err := nativeList[nativeRequest](tree[key], 1)
			if err != nil || len(records) != 1 {
				t.Fatal(err, records)
			}
			records[0].Text = original
			if tc.before != "" {
				records[0].Before.Text = tc.before
			}
			tree[key] = nativeJSON(records)
			delete(tree, "snapshot.json")
			meta.seal(tree)
			h := &zoneHistory{Version: 1, QueueClock: true, Epoch: f.z.now, SeedRevision: tc.revision, Bridge: &bridgeSeed{Files: tree}}
			if tc.before == "" && tc.revision == 34 {
				h.Events = submittedTextHistory34(t)
				full, err := replayConnectionHistory(t, h)
				if err != nil {
					t.Fatal(err)
				}
				answer, ok := full.z.queue.PendingReply("req-000000000002")
				if !ok || answer.Text != "核对完毕" {
					t.Fatal("changed legacy answer", answer)
				}
				h.Events = h.Events[:1]
			}
			prefix := nativeJSON(h.Events)
			g, err := replayConnectionHistory(t, h)
			if tc.want == "" {
				if err == nil {
					t.Fatal("accepted an unbound saved prompt")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.before == "" && len(h.Events) == 0 {
				tickSent(g)
			}
			g.restart()
			pending := g.z.queue.Pending()
			if len(pending) != 1 || pending[0].Text != original {
				t.Fatal("changed queue text", pending)
			}
			id := pending[0].ID
			before, ok := g.z.turns[id].terminal.SavedScreen()
			if !ok || before.Text != tc.want {
				t.Fatal("changed accepted prompt", before)
			}
			out, err := g.z.nativeSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			sent, err := nativeList[nativeRequest](out[key], 1)
			if err != nil || len(sent) != 1 || sent[0].Text != original || sent[0].Before == nil || sent[0].Before.Text != tc.want {
				t.Fatal("lost prompt at export", err, sent)
			}
			// Exercise the station's offline worker with both a preserved
			// raw prompt and an alias. It must resume without sending.
			g.z.processes = tc.before == original || tc.alias
			reply := g.send(assistCommand(id, "核对完毕"), "assistant")
			answer, ok := g.z.queue.PendingReply(id)
			if !ok || answer.Text != "核对完毕" || !slices.Equal(reply["steps"].([]string), []string{"wait", "after"}) {
				t.Fatal("sent twice or quoted the user in the reply", reply, answer)
			}
			if g.z.processes {
				host := g.z.assistantHost
				if host == nil || host.stats.Recovered != 1 || host.stats.Sends != 0 || host.stats.Calls != 2 {
					t.Fatal("offline worker did not continue from the existing receipt")
				}
			}
			g.restart()
			events := g.z.history.Events
			if len(events) <= len(h.Events) || events[len(events)-1].Revision < 35 ||
				len(h.Events) != 0 && !bytes.Equal(prefix, nativeJSON(events[:len(h.Events)])) {
				t.Fatal("old submission digest changed or current answer not recorded")
			}
		})
	}
}
