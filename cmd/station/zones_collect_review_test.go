package main

import (
	"bytes"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"wscompute/orca"
	"wscompute/wxbridge"
)

func reviewTree(group bool, count int) wxbridge.BridgeTree {
	tree := wxbridge.BridgeTree{
		nativeControl: []byte(`{"contacts":[{"name":"主控"},{"name":"乙方"}],"groups":[{"name":"合成组","self":"助手","agent":"codex","members":["甲","乙"]}]}`),
	}
	root, peer, member, question := nativeRoot, "主控", "", "第二问"
	if group {
		root, peer, member, question = nativeRoot+"peers/g1/", "合成组", "甲", "甲：第二问"
	}
	item := nativeRequest{ID: "bbbbbb000001", Text: question, At: "1699999910", State: "sent", Seen: "1699999910",
		Acked: true, Sender: member, SentAt: "1699999911", Before: &orca.SavedScreen{Handle: "term_synthetic", Text: question, Lines: []string{}}}
	tree[root+"queue/codex.json"] = nativeJSON([]nativeRequest{item})
	tree[root+"turns.json"] = []byte(`[{"target":"codex","start":1699999901,"end":1699999902},{"target":"codex","start":1699999911,"end":1699999912}]`)
	answer := "已核对"
	if count == 3 {
		answer = strings.Repeat("合", 3300)
	}
	parts, _ := orca.Split(answer, "codex", member)
	rows := []nativeReply{}
	for i, part := range parts {
		if i < count {
			rows = append(rows, nativeReply{ID: fmt.Sprintf("%012x", 0x600+i), Text: part, To: peer, Target: "codex"})
		}
	}
	tree[nativeRoot+"sendq.json"] = nativeJSON(rows)
	return tree
}

func reviewItems(f *collectionFlow) []row {
	f.t.Helper()
	status := f.send(zoneInput{Op: "assistant-status", Mode: "review"}, "assistant-status")
	items, ok := status["items"].([]row)
	if !ok || items == nil || status["mode"] != "review" || len(status) != 3 {
		f.t.Fatal("unexpected review response", status)
	}
	return items
}

func checkReview(f *collectionFlow, count int) {
	f.t.Helper()
	p := f.z.queue.Pending()[0]
	want := []row{{"id": p.ID, "thread": p.Sender, "agent": p.Agent, "reason": "possible-repeat", "same_route_rows": count}}
	if got := reviewItems(f); !reflect.DeepEqual(got, want) {
		f.t.Fatal("wrong candidate count or unnecessary disclosure", got)
	}
}

func TestBridgeReviewReadOnly(t *testing.T) {
	for _, group := range []bool{false, true} {
		for _, count := range []int{0, 1, 3} {
			g, err := loadRetrySeed(t, reviewTree(group, count))
			if err != nil {
				t.Fatal(err)
			}
			before := turnsSnapshot(g)
			queue, err := g.z.queue.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			notes := slices.Clone(g.z.dispatch.notes)
			history := nativeJSON(g.z.history)
			at := g.z.now
			checkReview(g, count)
			checkReview(g, count)
			if count > 0 {
				g.reject(zoneInput{Op: "ack", ID: notes[0].id})
			}
			after, err := g.z.queue.Snapshot()
			if err != nil || !bytes.Equal(queue, after) || !bytes.Equal(history, nativeJSON(g.z.history)) ||
				!reflect.DeepEqual(notes, g.z.dispatch.notes) || !maps.EqualFunc(before, turnsSnapshot(g), bytes.Equal) ||
				g.z.assistantHost != nil || !g.z.now.Equal(at) {
				t.Fatal("review changed the queue, files, history, worker, or clock", err)
			}
			g.restart()
			checkReview(g, count)
			cold, err := loadRetrySeed(t, before)
			if err != nil {
				t.Fatal(err)
			}
			checkReview(cold, count)
			if count == 3 {
				checkReview(hostCycle(t, g, false), count)
				checkReview(hostCycle(t, g, true), count)
			}
		}
	}
}

// Captured from 9432744 (v0.1.63). These two identical answers can have
// different origins. Reviewing the closed interval must not consume either.
func TestBridgeReviewReceiptsV36(t *testing.T) {
	g, err := loadRetrySeed(t, reviewTree(false, 1))
	if err != nil {
		t.Fatal(err)
	}
	checkReview(g, 1)
	for mode, want := range map[string]string{
		"":        `{"action":"assistant-status","items":[{"agent":"codex","can_compute":false,"delay":0,"has_result":false,"id":"req-000000000002","next":"wait","position":1,"synthetic":true,"thread":"ext-codex"}]}`,
		"collect": `{"action":"assistant-status","items":[{"agent":"codex","can_compute":false,"delay":0,"handle":"term_synthetic","has_result":false,"id":"req-000000000002","next":"wait","origin":"84a7ebf4d5074bcfb1e3ba9b091b109b9b3c107e95751d6248886ad3c305b1d8","position":1,"synthetic":true,"thread":"ext-codex"}]}`,
	} {
		if got := string(nativeJSON(g.send(zoneInput{Op: "assistant-status", Mode: mode}, "assistant-status"))); got != want {
			t.Fatal("default response changed", mode, got)
		}
	}
	p := g.z.queue.Pending()[0]
	g.send(assistCommand(p.ID, "已核对"), "assistant")
	g.restart()
	peek := zoneInput{Op: "dispatch-peek"}
	for _, action := range []string{"notice", "outbox"} {
		if got := reviewItems(g); len(got) != 0 {
			t.Fatal("completed request still under review", got)
		}
		r := g.send(peek, action)
		if r["to"] != "主控" || !slices.Equal(r["parts"].([]string), []string{"[codex] 已核对"}) {
			t.Fatal("changed the pending or newly collected answer", r)
		}
		g.send(zoneInput{Op: "ack", ID: r["id"].(string)}, "ack")
	}
	g.reject(peek)
	g.restart()
	want := []string{
		"7c3d36cc7de9f7ffb29346c9b49997402a7521383e16872ab87c0388b08a7e73",
		"4a1e837e885e5594750efaed30fa3c0349bf82538919612ce10b3ea07fa59ec5",
		"0d72184d81d06b9c6c63c64976bdaf3a52c49ad19b17f059d1b3ad79099fca30",
		"909f9eaa831e43b0c73af43223cbed2352e7d3f942c517fd65dbfca541a99489",
		"e40218e7b078a9a5bc2ca508eb62da699c82a4557a8c878521f51bb26e6204cf",
	}
	if len(g.z.history.Events) != len(want) {
		t.Fatal("review appended an event")
	}
	for i, event := range g.z.history.Events {
		if fmt.Sprintf("%x", event.Result) != want[i] {
			t.Fatal("old receipt changed", i, event.Request.Op)
		}
	}
}

func TestBridgeReviewRouteAndGates(t *testing.T) {
	tree := reviewTree(true, 1)
	tree[nativeRoot+"sendq.json"] = []byte(`[
		{"id":"earlier","target":"codex","to":"合成组","text":"甲：内容不相同"},
		{"id":"another","target":"codex","to":"合成组","text":"乙：已核对"},
		{"id":"direct","target":"codex","to":"主控","text":"甲：已核对"},
		{"id":"ack","target":"codex","to":"合成组","text":"甲：已开始处理","kind":"ack"}
	]`)
	g, err := loadRetrySeed(t, tree)
	if err != nil {
		t.Fatal(err)
	}
	checkReview(g, 1)
	for _, q := range []zoneInput{
		{Op: "assistant-status", Mode: "review", ID: g.z.queue.Pending()[0].ID},
		{Op: "assistant-status", Mode: "review", Assistant: &assistantInput{}},
		{Op: "assistant-status", Mode: "review", Seconds: 1},
		{Op: "assistant", Mode: "review", Assistant: &assistantInput{}},
	} {
		g.reject(q)
	}
	g.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "mode")
	g.reject(zoneInput{Op: "assistant-status", Mode: "review"})
	g.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 2}, "mode")
	checkReview(g, 1)
	notice := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
	checkReview(g, 1)
	g.send(zoneInput{Op: "ack", ID: notice["id"].(string)}, "ack")
	g.restart()
	checkReview(g, 0)
	g.send(turnsRoster("主控"), "roster")
	if rows := reviewItems(g); len(rows) != 0 {
		t.Fatal("revoked chat disclosed", rows)
	}
	tree = groupSenderSeed("sent", "乙", "甲：请核对")
	tree[groupTurns] = []byte(`[{"target":"codex","start":1700000000,"end":1700000000}]`)
	h := &zoneHistory{Version: 1, QueueClock: true, Epoch: g.z.now, SeedRevision: 35, Bridge: &bridgeSeed{Files: tree}}
	old, err := replayConnectionHistory(t, h)
	if err != nil {
		t.Fatal(err)
	}
	if rows := reviewItems(old); len(rows) != 0 {
		t.Fatal("unverified sender disclosed", rows)
	}
}

func TestBridgeReviewNeedsClosedTurn(t *testing.T) {
	for _, turns := range []string{
		"", "[]",
		`[{"target":"codex","start":1699999911,"end":null}]`,
		`[{"target":"codex","start":1699999910,"end":1699999912}]`,
		`[{"target":"claude","start":1699999911,"end":1699999912}]`,
		`[{"target":"codex","start":1699999911,"end":1699999912},{"target":"codex","start":1699999913,"end":1699999914}]`,
	} {
		tree := reviewTree(false, 1)
		if turns == "" {
			delete(tree, rootTurns)
		} else {
			tree[rootTurns] = []byte(turns)
		}
		g, err := loadRetrySeed(t, tree)
		if err != nil {
			t.Fatal(err)
		}
		if got := reviewItems(g); len(got) != 0 {
			t.Fatal("matched a stale, open or missing interval", turns, got)
		}
	}
	for _, state := range []string{"queued", "sending"} {
		tree := groupSenderSeed(state, "甲", "甲：请核对")
		tree[groupTurns] = []byte(`[{"target":"codex","start":1700000000,"end":1700000000}]`)
		g, err := loadRetrySeed(t, tree)
		if err != nil {
			t.Fatal(err)
		}
		if got := reviewItems(g); len(got) != 0 {
			t.Fatal("reviewed a request outside the sent phase", state, got)
		}
	}
}
