package main

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

const nativeAliasConfig = `{"worktree":"name:global","defaultTarget":"review","targets":{
    "helper":{"environment":"ws01","agent":"claude"},
    "review":{"environment":"ws01","agent":"codex","worktree":"branch:review"}
}}`

func TestNativeConnectionAliasSent(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	nativeConnection(f, nativeAliasConfig, "")
	first := f.send(assistMessage("alias", "请检查这段合成数据"), "forward")
	if first["agent"] != "review" || first["thread"] != "ext-review" {
		t.Fatal("wrong default alias", first)
	}
	sent := tickSent(f)
	f.send(assistMessage("second", "@review 第二次检查"), "forward")
	tree, err := f.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	var cfg bridgeConfig
	if err := json.Unmarshal(tree[nativeRoot+"config.json"], &cfg); err != nil || cfg.DefaultTarget != "review" {
		t.Fatal("lost alias configuration", cfg, err)
	}
	records, err := nativeList[nativeRequest](tree[nativeRoot+"queue/review.json"], 2)
	if err != nil || len(records) != 2 || records[0].State != "sent" || records[1].State != "queued" ||
		tree[nativeRoot+"queue/codex.json"] != nil || tree[nativeRoot+"queue/helper.json"] == nil ||
		tree[nativeRoot+"peers/2/queue/review.json"] != nil || tree[nativeRoot+"peers/g1/queue/review.json"] != nil {
		t.Fatal("lost or misrouted alias queue", records, err)
	}
	meta, err := readNativeIndex(tree)
	if err != nil {
		t.Fatal(err)
	}
	link := meta.Tasks[records[0].ID]
	if link.Engine != "codex" || link.Thread != "ext-review" || link.Worktree != "branch:review" || !link.CanCompute {
		t.Fatal("alias sent receipt is not pinned", link)
	}
	check := func(g *collectionFlow) {
		t.Helper()
		checkNativeTarget(g, "ext-review", "ws01", "target", "branch:review")
		checkNativeTarget(g, "ext-helper", "ws01", "worktree", "name:global")
		checkNativeTarget(g, "ext-claude-2", "ws01", "worktree", "name:global")
		checkNativeTarget(g, "ext-codex-g1", "ws01", "worktree", "name:global")
		if pending := g.z.queue.Pending(); len(pending) != 2 {
			t.Fatal("missing imported turns", pending)
		} else {
			for _, p := range pending {
				v := g.z.turns[p.ID]
				if p.Agent != "review" || v.agent != "review" || v.choice.Agent != "codex" || v.thread != "ext-review" || v.peer != "主控" {
					t.Fatal("alias lost its original engine or sender", p)
				}
			}
		}
	}
	check(hostCycle(t, f, false))
	check(hostCycle(t, f, true))
	g := nativeStoreFlow(t, nativeFresh(t, tree))
	check(g)
	g.restart()
	check(g)
	g.tick(bridgeTickInput{})
	again, err := g.z.nativeSnapshot()
	if err != nil || again[nativeRoot+"queue/review.json"] == nil {
		t.Fatal("second export lost the alias", err)
	}
	items := g.send(zoneInput{Op: "assistant-status", Mode: "collect"}, "assistant-status")["items"].([]row)
	if len(items) != 2 || items[1]["next"] != "queued" || items[0]["thread"] != "ext-review" || items[0]["handle"] != sent["handle"] || items[0]["origin"] == nil {
		t.Fatal("lost the original receipt", items)
	}
	current := items[0]
	answer := observedTurn(current, "answer", "已核对合成数据")
	answer["origin"] = current["origin"]
	checkCollected(t, tickCollected(g, 1, answer), current, "completed", "wait", "after")
	g.restart()
	if pending := g.z.queue.Pending(); len(pending) != 1 || pending[0].Agent != "review" || pending[0].Position != 1 {
		t.Fatal("wrong queue advanced", pending)
	}
	// A new checksum is not evidence that a sent receipt belongs to a
	// different engine or worktree.
	for _, mutated := range []string{
		strings.Replace(nativeAliasConfig, "codex", "claude", 1),
		strings.Replace(nativeAliasConfig, "branch:review", "name:other", 1),
	} {
		altered := maps.Clone(tree)
		delete(altered, "snapshot.json")
		altered[nativeRoot+"config.json"] = []byte(mutated)
		meta.seal(altered)
		rejectNativeConnection(t, altered)
	}
}

func TestNativeConnectionAttachConfigurationOnly(t *testing.T) {
	const attach = `{"defaultTarget":"review","targets":{"review":{"environment":"ws01","agent":"codex","mode":"attach","terminal":"review-window"}}}`
	tree := wxbridge.BridgeTree{
		nativeControl:              []byte(`{"contacts":[{"name":"主控","agent":"claude"}]}`),
		nativeRoot + "config.json": []byte(attach),
	}
	g := nativeStoreFlow(t, nativeFresh(t, tree))
	g.restart()
	exported, err := g.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	var c bridgeConfig
	if err = json.Unmarshal(exported[nativeRoot+"config.json"], &c); err != nil || c.DefaultTarget != "review" || exported[nativeRoot+"queue/review.json"] == nil {
		t.Fatal("lost unbound attach settings", c, err)
	}
	target, ok := g.z.loop.connection.active.Targets.Chat("review")
	if !ok || target.Mode != "attach" || target.Terminal != "review-window" || target.Engine != "codex" || len(g.z.terminalOwners) != 0 {
		t.Fatal("configuration created a terminal or changed its target", target)
	}
	f := collectionStart(t, false)
	nativeConnection(f, nativeAliasConfig, "")
	f.send(assistMessage("attach", "@review 合成消息"), "forward")
	tickSent(f)
	withSent, err := f.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	// An original-format tree has no snapshot index. The expected refusal
	// must come from the binding mode itself, not a stale checksum.
	tree[nativeRoot+"queue/review.json"] = withSent[nativeRoot+"queue/review.json"]
	own := maps.Clone(tree)
	own[nativeRoot+"config.json"] = []byte(nativeAliasConfig)
	recovered := nativeStoreFlow(t, nativeFresh(t, own))
	if len(recovered.z.terminalOwners) != 1 {
		t.Fatal("own handle did not restore before attach-mode check")
	}
	rejectNativeConnection(t, tree)
}

func TestNativeConnectionAliasQueueBinding(t *testing.T) {
	tree := wxbridge.BridgeTree{
		nativeControl:                    []byte(`{"contacts":[{"name":"主控","agent":"claude"}]}`),
		nativeRoot + "config.json":       []byte(nativeAliasConfig),
		nativeRoot + "queue/helper.json": []byte(`[{"id":"old","at":1700000000,"text":"测试消息","state":"queued"}]`),
	}
	g := nativeStoreFlow(t, nativeFresh(t, tree))
	g.restart()
	pending := g.z.queue.Pending()
	if len(pending) != 1 || pending[0].Agent != "helper" || g.z.turns[pending[0].ID].choice.Agent != "claude" {
		t.Fatal("alias was not restored as a separate queue", pending)
	}
	for _, key := range []string{"unknown", "Helper", "codex"} {
		altered := maps.Clone(tree)
		altered[nativeRoot+"queue/"+key+".json"] = altered[nativeRoot+"queue/helper.json"]
		delete(altered, nativeRoot+"queue/helper.json")
		rejectNativeConnection(t, altered)
	}
}
