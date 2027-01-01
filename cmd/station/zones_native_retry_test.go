package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/orca"
	"wscompute/wxbridge"
)

func nativeRetrySeed() wxbridge.BridgeTree {
	return wxbridge.BridgeTree{
		nativeControl:                   []byte(`{"contacts":[{"name":"主控","agent":"claude"}]}`),
		nativeRoot + "agents.json":      []byte(`{"codex":{"handle":"term_sample","createdAt":1699999998,"lastTry":1699999997}}`),
		nativeRoot + "queue/codex.json": []byte(`[{"id":"51ad7849cc11","at":1700000000,"text":"核对 @合成/表格.txt","state":"sending","retry":"request-1","acked":true}]`),
	}
}

func TestNativeRetryReceiptResume(t *testing.T) {
	tree := nativeRetrySeed()
	f := nativeStoreFlow(t, nativeFresh(t, tree))
	check := func(g *collectionFlow) string {
		t.Helper()
		p := g.z.queue.Pending()
		if len(p) != 1 || p[0].Text != "核对 @合成/表格.txt" || p[0].Sender != "ext-codex" ||
			g.z.queue.Ready(p[0].ID) || g.z.assistantHost != nil || len(g.z.dispatch.notes) != 0 {
			t.Fatal("import changed or resubmitted the uncertain request", p)
		}
		id := p[0].ID
		progress, ok := g.z.queue.Progress(id)
		if !ok || progress.Phase != "sending" || progress.RetryID != "request-1" {
			t.Fatal(progress)
		}
		return id
	}
	id := check(f)
	f.reject(assistCommand(id, "提前给出的答案"))
	f.reject(zoneInput{Op: "backend", ID: id, Backend: &orca.Frame{Kind: "open", Retry: "request-1"}})
	out, err := f.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out[nativeRoot+"agents.json"], []byte("term_sample")) ||
		!bytes.Contains(out[nativeRoot+"queue/codex.json"], []byte(`"retry":"request-1"`)) {
		t.Fatal("lost retry binding")
	}
	g := nativeStoreFlow(t, nativeFresh(t, out))
	id = check(g)
	sent := tickSent(g)
	if sent["id"] != id || sent["handle"] != "term_sample" || !slices.Equal(sent["steps"].([]string), []string{"open", "list", "before", "send"}) {
		t.Fatal("retry opened another terminal or checked for a fresh submission", sent)
	}
	if host := g.z.assistantHost; host == nil || host.stats.Sends != 0 || host.stats.Recovered != 1 {
		t.Fatal("receipt lookup counted as a new submission")
	}
	if progress, ok := g.z.queue.Progress(id); !ok || progress.Phase != "sent" || progress.RetryID != "" || len(g.z.dispatch.notes) != 0 {
		t.Fatal("missing receipt or duplicate early ack", progress)
	}
	if got := tickCollected(g, 0); len(got) != 0 {
		t.Fatal("resubmitted after confirmation", got)
	}
	g.restart()
	saved, ok := g.z.turns[id].terminal.SavedScreen()
	if !ok || saved.Text != "核对 合成/表格.txt" || saved.Handle != "term_sample" {
		t.Fatal("lost accepted text", saved)
	}
	again, err := g.z.nativeSnapshot()
	if err != nil || bytes.Contains(again[nativeRoot+"queue/codex.json"], []byte("request-1")) {
		t.Fatal(err, "kept a resolved retry")
	}
	h := nativeStoreFlow(t, nativeFresh(t, again))
	queued := h.z.queue.Pending()[0]
	got := h.send(assistCommand(queued.ID, "核对完毕"), "assistant")
	if !slices.Equal(got["steps"].([]string), []string{"wait", "after"}) {
		t.Fatal(got)
	}
	answer, ok := h.z.queue.PendingReply(queued.ID)
	if !ok || answer.Text != "核对完毕" {
		t.Fatal(answer)
	}
	h.restart()
	if len(h.z.queue.Pending()) != 0 {
		t.Fatal("completed request resurfaced")
	}
}

func TestNativeRetryHistoryGate(t *testing.T) {
	for _, rev := range []uint8{34, 35, 36} {
		h := &zoneHistory{Version: 1, SeedRevision: rev, Bridge: &bridgeSeed{Files: nativeRetrySeed()}, QueueClock: true, Epoch: time.Unix(1700000000, 0).UTC()}
		g, err := replayConnectionHistory(t, h)
		if rev < 36 {
			if err == nil {
				t.Fatal("old revision accepted new native evidence", rev)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		g.restart()
		got := tickSent(g)
		if got["handle"] != "term_sample" || strings.Contains(strings.Join(got["steps"].([]string), " "), "create") {
			t.Fatal(got)
		}
		g.restart()
	}
}

func TestNativeRetryAckAndFollower(t *testing.T) {
	tree := nativeRetrySeed()
	const key = nativeRoot + "queue/codex.json"
	tree[key] = bytes.Replace(tree[key], []byte(`,"acked":true}`), []byte(`},{"id":"later","at":1700000000,"text":"第二条","state":"queued"}`), 1)
	f, err := loadRetrySeed(t, tree)
	if err != nil {
		t.Fatal(err)
	}
	pending := f.z.queue.Pending()
	if len(pending) != 2 {
		t.Fatal(pending)
	}
	head, later := pending[0].ID, pending[1].ID
	f.reject(assistCommand(later, ""))
	if sent := tickSent(f); sent["id"] != head || sent["handle"] != "term_sample" {
		t.Fatal(sent)
	}
	f.restart()
	if rows := tickCollected(f, 0); len(rows) != 0 {
		t.Fatal("dispatched follower before receipt collection", rows)
	}
	if notes := f.z.dispatch.notes; len(notes) != 1 || notes[0].kind != "ack" || notes[0].request != head || notes[0].to != "主控" {
		t.Fatal("wrong acknowledgement after restart", notes)
	}
	f.send(assistCommand(head, "已完成"), "assistant")
	if len(f.z.dispatch.notes) != 0 {
		t.Fatal("unsent acknowledgement survived the answer")
	}
	if sent := tickSent(f); sent["id"] != later || sent["handle"] != "term_sample" || !slices.Contains(sent["steps"].([]string), "idle") {
		t.Fatal("follower inherited a receipt or lost the pane", sent)
	}
	f.restart()
}

func TestNativeRetryHostAndOldRequest(t *testing.T) {
	// The original queue has no 24-hour cutoff. Only the receipt can
	// establish that a retry has expired.
	tree := nativeRetrySeed()
	tree[nativeRoot+"queue/codex.json"] = bytes.ReplaceAll(tree[nativeRoot+"queue/codex.json"], []byte("1700000000"), []byte("1699000000"))
	tree[nativeRoot+"agents.json"] = bytes.ReplaceAll(tree[nativeRoot+"agents.json"], []byte("169999999"), []byte("169899999"))
	f, err := loadRetrySeed(t, tree)
	if err != nil {
		t.Fatal(err)
	}
	for _, backup := range []bool{false, true} {
		g := hostCycle(t, f, backup)
		if g.z.assistantHost != nil {
			t.Fatal("started assistant while restoring host")
		}
		r := tickSent(g)
		if r["handle"] != "term_sample" || !slices.Equal(r["steps"].([]string), []string{"open", "list", "before", "send"}) {
			t.Fatal("lost saved request on host restart", backup, r)
		}
		g.restart()
		if extra := tickCollected(g, 0); len(extra) != 0 {
			t.Fatal("host replay sent a second request", backup, extra)
		}
	}
}

func TestNativeRetryConflictingScreen(t *testing.T) {
	for _, entry := range []string{
		`{"codex":{"handle":"term_other"}}`,
		`{"claude":{"handle":"term_sample"}}`,
	} {
		tree := nativeRetrySeed()
		tree[nativeRoot+"agents.json"] = []byte(entry)
		tree[nativeRoot+"queue/codex.json"] = []byte(`[{"id":"confirmed","text":"正文","state":"sent","at":1699999999,"sentAt":1700000000,"before":{"handle":"term_sample","text":"正文","lines":[]}}]`)
		if _, err := loadRetrySeed(t, tree); err == nil {
			t.Fatal("accepted a conflicting saved screen", entry)
		}
	}
}

func TestNativeRetryRetiredPane(t *testing.T) {
	g, err := loadRetrySeed(t, nativeRetrySeed())
	if err != nil {
		t.Fatal(err)
	}
	p := g.z.queue.Pending()[0]
	g.z.backend.Relaunch(p.Session, true)
	if _, err := g.z.nativeSnapshot(); err == nil {
		t.Fatal("exported retired handle")
	}
	if rows := tickCollected(g, 0); len(rows) != 0 || g.z.assistantHost != nil || g.z.queue.Ready(p.ID) {
		t.Fatal("replaced retired pane", rows)
	}
}

func loadRetrySeed(t *testing.T, tree wxbridge.BridgeTree) (*collectionFlow, error) {
	t.Helper()
	now := time.Unix(1700000000, 0).UTC()
	if meta, err := readNativeIndex(tree); err == nil && !meta.At.IsZero() {
		now = meta.At
	}
	return replayConnectionHistory(t, &zoneHistory{Version: 1, QueueClock: true, Epoch: now, SeedRevision: 36, Bridge: &bridgeSeed{Files: tree}})
}

func TestNativeRetryRejectsInconsistentEvidence(t *testing.T) {
	const agents = nativeRoot + "agents.json"
	const queue = nativeRoot + "queue/codex.json"
	for _, tc := range []struct{ name, key, from, to string }{
		{"absent", agents, "", ""},
		{"missing-owner", agents, "codex", "claude"},
		{"wrong-agent", agents, "codex", "unknown"},
		{"invalid-handle", agents, "term_sample", "another"},
		{"empty-handle", agents, "term_sample", ""},
		{"future-pane", agents, "1699999998", "1700000001"},
		{"replaced", agents, `"handle"`, `"replace":true,"handle"`},
		{"empty-retry", queue, "request-1", ""},
		{"long-retry", queue, "request-1", strings.Repeat("号", 201)},
		{"control", queue, "request-1", `req\nuest`},
		{"fresh", queue, "sending", "queued"},
		{"already-sent", queue, "sending", "sent"},
		{"foreign-sender", queue, `"acked"`, `"sender":"甲","acked"`},
		{"already-screen", queue, `"acked"`, `"before":{"handle":"term_sample","lines":[],"text":"正文"},"acked"`},
		{"future-request", queue, "1700000000", "1700000001"},
		{"non-head", queue, "[", `[{"id":"earlier","state":"queued","at":1699999998,"text":"第一条"},`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := nativeRetrySeed()
			if tc.from == "" {
				delete(tree, tc.key)
			} else {
				tree[tc.key] = bytes.Replace(tree[tc.key], []byte(tc.from), []byte(tc.to), 1)
				if !json.Valid(tree[tc.key]) {
					t.Fatal("invalid fixture JSON")
				}
			}
			if _, err := loadRetrySeed(t, tree); err == nil {
				t.Fatal("accepted unbound receipt", tc.name)
			}
		})
	}
}

func nativeGroupRetrySeed() wxbridge.BridgeTree {
	tree := nativeRetrySeed()
	tree[nativeControl] = []byte(`{"contacts":[{"name":"主控","agent":"claude"}],"groups":[{"name":"合成组","self":"@助手","agent":"codex","members":["@甲","乙"]}]}`)
	tree[nativeRoot+"peers/g1/agents.json"] = []byte(`{"codex":{"handle":"term_group","createdAt":1699999997,"lastTry":1699999996}}`)
	tree[nativeRoot+"peers/g1/queue/codex.json"] = []byte(`[{"id":"group1","at":1700000000,"state":"sending","text":"甲：请核对","sender":"甲","retry":"request-2","acked":true}]`)
	return tree
}

func TestNativeRetryGroupOwners(t *testing.T) {
	g, err := loadRetrySeed(t, nativeGroupRetrySeed())
	if err != nil {
		t.Fatal(err)
	}
	g.restart()
	tree, err := g.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	g, err = loadRetrySeed(t, tree)
	if err != nil {
		t.Fatal(err)
	}
	rows := tickCollected(g, 0)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	want := map[string]string{"ext-codex": "term_sample", "ext-codex-g1": "term_group"}
	for _, r := range rows {
		thread := r["thread"].(string)
		if r["handle"] != want[thread] || !slices.Equal(r["steps"].([]string), []string{"open", "list", "before", "send"}) {
			t.Fatal(r)
		}
		delete(want, thread)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
	g.restart()
	for _, item := range g.z.queue.Pending() {
		turn := g.z.turns[item.ID]
		if item.Sender == "ext-codex-g1" && (turn.peer != "合成组" || turn.member != "甲") || item.Sender == "ext-codex" && (turn.peer != "主控" || turn.member != "") {
			t.Fatal("moved retry across peers")
		}
		g.send(assistCommand(item.ID, "提交已核对"), "assistant")
	}
	g.restart()
	if len(g.z.queue.Pending()) != 0 {
		t.Fatal("group work repeated")
	}
}

func TestNativeRetryRejectsRevokedOrChangedOwners(t *testing.T) {
	const agent = nativeRoot + "peers/g1/agents.json"
	const key = nativeRoot + "peers/g1/queue/codex.json"
	for _, tc := range []struct{ key, from, to string }{
		{agent, "term_group", "term_sample"},
		{key, "request-2", "request-1"},
		{key, `"sender":"甲"`, `"sender":"丙"`},
		{key, `"sender":"甲"`, `"sender":"乙"`},
		{key, "甲：请核对", "甲： "},
		{key, `"sender":"甲"`, `"sender":"@甲"`},
	} {
		tree := nativeGroupRetrySeed()
		tree[tc.key] = bytes.Replace(tree[tc.key], []byte(tc.from), []byte(tc.to), 1)
		if _, err := loadRetrySeed(t, tree); err == nil {
			t.Fatal("accepted mixed owner or handle", tc)
		}
	}
	g, err := loadRetrySeed(t, nativeGroupRetrySeed())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ key, from, to string }{
		{agent, "term_group", "term_other"},
		{key, "request-2", "request-3"},
		{key, `"sender":"甲"`, `"sender":"乙"`},
		{key, "请核对", "新正文"},
		{key, `"acked":true`, `"acked":false`},
	} {
		tree, err := g.z.nativeSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		meta, err := readNativeIndex(tree)
		if err != nil {
			t.Fatal(err)
		}
		tree[tc.key] = bytes.Replace(tree[tc.key], []byte(tc.from), []byte(tc.to), 1)
		delete(tree, "snapshot.json")
		meta.seal(tree)
		if _, err := loadRetrySeed(t, tree); err == nil {
			t.Fatal("reindexed evidence changed identity", tc)
		}
	}
	g.send(turnsRoster("主控"), "roster")
	g.restart()
	rows := tickCollected(g, 0)
	if len(rows) != 1 || rows[0]["handle"] != "term_sample" {
		t.Fatal("continued a revoked group", rows)
	}
}

func TestNativeRetryAliasMustKeepSelector(t *testing.T) {
	tree := nativeRetrySeed()
	tree[nativeRoot+"config.json"] = []byte(nativeAliasConfig)
	tree[nativeRoot+"agents.json"] = bytes.ReplaceAll(tree[nativeRoot+"agents.json"], []byte("codex"), []byte("review"))
	tree[nativeRoot+"queue/review.json"] = tree[nativeRoot+"queue/codex.json"]
	delete(tree, nativeRoot+"queue/codex.json")
	g, err := loadRetrySeed(t, tree)
	if err != nil {
		t.Fatal(err)
	}
	before, err := g.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	meta, err := readNativeIndex(before)
	if err != nil {
		t.Fatal(err)
	}
	link := meta.Tasks["51ad7849cc11"]
	if link.Retry == "" || link.Engine != "codex" || link.Worktree != "branch:review" || link.Thread != "ext-review" {
		t.Fatal(link)
	}
	h, err := loadRetrySeed(t, before)
	if err != nil {
		t.Fatal(err)
	}
	sent := tickSent(h)
	if sent["thread"] != "ext-review" || sent["handle"] != "term_sample" {
		t.Fatal(sent)
	}
	saved, ok := h.z.turns[sent["id"].(string)].terminal.SavedScreen()
	if !ok || saved.Text != "核对 合成/表格.txt" {
		t.Fatal(saved)
	}
	for _, cfg := range []string{
		strings.Replace(nativeAliasConfig, "branch:review", "branch:other", 1),
		strings.Replace(nativeAliasConfig, "codex", "claude", 1),
		strings.Replace(nativeAliasConfig, `"agent":"codex"`, `"agent":"codex","mode":"attach","terminal":"ext-review"`, 1),
	} {
		before[nativeRoot+"config.json"] = []byte(cfg)
		delete(before, "snapshot.json")
		meta.seal(before)
		if _, err := loadRetrySeed(t, before); err == nil {
			t.Fatal("changed target accepted", cfg)
		}
	}
}
