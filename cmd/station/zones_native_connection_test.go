package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"wscompute/wxbridge"
)

func nativeConnection(f *collectionFlow, cfg, why string) {
	f.t.Helper()
	s := f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Config: json.RawMessage(cfg), Restart: true}})
	if s["why"] != why {
		f.t.Fatalf("expected connection reason %q, got %v", why, s)
	}
}

func nativeTarget(thread string) zoneInput {
	return zoneInput{Op: "assistant-status", Mode: "target", ID: thread}
}

func checkNativeTarget(f *collectionFlow, thread, workspace, source, selector string) {
	f.t.Helper()
	got := f.send(nativeTarget(thread), "assistant-status")
	if got["workspace"] != workspace || got["thread"] != thread || got["source"] != source || got["worktree"] != selector {
		f.t.Fatal("wrong target after migration", got)
	}
}

func TestNativeConnectionActiveConfigAndStablePrimary(t *testing.T) {
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "roster", Roster: json.RawMessage(`{
		"contacts":[{"name":"乙"},{"name":"主控"}],
		"groups":[{"name":"项目组","self":"助手","members":["张三"],"agent":"codex"}]
	}`)}, "roster")
	nativeConnection(f, `{"quote":"inline","outAuto":false,"worktree":"branch:global","defaultTarget":"codex",
		"targets":{"codex":{"environment":"ws01","mode":"own","worktree":"name:primary"}}}`, "")
	// A later observation does not replace the running connection until a reload.
	f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Config: json.RawMessage(`{"worktree":"branch:next"}`)}})
	check := func(g *collectionFlow) {
		t.Helper()
		if !g.z.wechat.SavedMode().Inline || g.z.outbound.Automatic() {
			t.Fatal("lost inline quote or disabled automatic output setting")
		}
		g.reject(nativeTarget("ext-claude"))
		checkNativeTarget(g, "ext-codex", "ws01", "target", "name:primary")
		checkNativeTarget(g, "ext-claude-2", "ws01", "worktree", "branch:global")
		checkNativeTarget(g, "ext-codex-g1", "ws01", "worktree", "branch:global")
	}
	check(f)
	f.restart()
	tree, err := f.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Worktree, DefaultTarget string
		Targets                 map[string]struct{ Environment, Worktree string }
	}
	if err := json.Unmarshal(tree[nativeRoot+"config.json"], &cfg); err != nil {
		t.Fatal(err)
	}
	codex := cfg.Targets["codex"]
	if cfg.Worktree != "branch:global" || cfg.DefaultTarget != "codex" || len(cfg.Targets) != 1 ||
		codex.Environment != "ws01" || codex.Worktree != "name:primary" {
		t.Fatal("wrong configuration on disk", cfg)
	}
	g := nativeStoreFlow(t, nativeFresh(t, tree))
	check(g)
	g.restart()
	g.tick(bridgeTickInput{})
	check(g)
	if msg := g.send(assistMessage("new", "新问题"), "forward"); msg["thread"] != "ext-codex" {
		t.Fatal("wrong primary after roster reorder", msg)
	}
}

func TestNativeConnectionPendingReceipt(t *testing.T) {
	f := collectionStart(t, false)
	const config = `{"worktree":"branch:first"}`
	nativeConnection(f, config, "")
	f.send(collectionMsg("original"), "forward")
	first := tickSent(f)
	tree, err := f.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	g := nativeStoreFlow(t, nativeFresh(t, tree))
	g.restart()
	status := zoneInput{Op: "assistant-status", Mode: "collect"}
	items := g.send(status, "assistant-status")["items"].([]row)
	if len(items) != 1 || items[0]["handle"] != first["handle"] || items[0]["thread"] != first["thread"] {
		t.Fatal("lost pending receipt", items)
	}
	current := items[0]
	origin, ok := current["origin"].(string)
	if !ok || origin == "" {
		t.Fatal("missing imported receipt identity", current)
	}
	nativeConnection(g, `{"worktree":"branch:second"}`, "bad-targets")
	g.restart()
	g.reject(assistCommand(current["id"].(string), "错误目录"))
	nativeConnection(g, config, "")
	answer := observedTurn(current, "answer", "新的答复")
	answer["origin"] = origin
	checkCollected(t, tickCollected(g, 1, answer), current, "completed", "wait", "after")
	g.restart()
	g.confirm(g.send(zoneInput{Op: "peek"}, "outbox"))
	nativeConnection(g, `{"worktree":"branch:second"}`, "")

	// Recompute the hashes after a configuration change. The independent
	// sent-task binding still belongs to the first tree.
	index, err := readNativeIndex(tree)
	if err != nil || len(index.Tasks) != 1 {
		t.Fatal("missing task binding", err)
	}
	for _, link := range index.Tasks {
		if link.Worktree != "branch:first" {
			t.Fatal("missing worktree on submitted task", link)
		}
	}
	delete(tree, "snapshot.json")
	tree[nativeRoot+"config.json"] = []byte(`{"worktree":"branch:second"}`)
	index.seal(tree)
	if _, err := readNativeIndex(tree); err != nil {
		t.Fatal("invalid test index", err)
	}
	rejectNativeConnection(t, tree)
}

func TestNativeConnectionLegacyReplayOnly(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"worktree":"branch:legacy"}`, "")
	f.send(collectionMsg("old"), "forward")
	first := tickSent(f)
	tree, err := f.z.projectHostTargets(true, true, true, false)
	if err != nil {
		t.Fatal(err)
	}
	m, err := checkHostFiles(tree)
	if err != nil || m.Targets || len(m.Replay) != 1 || m.Replay[0] != "ws02" {
		t.Fatal("not a legacy replay-only backup", m, err)
	}
	z, err := readHostSnapshot(t.Context(), tree)
	if err != nil {
		t.Fatal("cannot load older backup", err)
	}
	t.Cleanup(z.close)
	g := &collectionFlow{t, z}
	g.restart()
	checkNativeTarget(g, "ext-codex", "ws01", "worktree", "branch:legacy")
	checkCollected(t, tickCollected(g, 1, observedTurn(first, "answer", "旧版答复")), first, "completed", "wait", "after")
}

func TestNativeConnectionLegacyDefaultOnly(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"defaultTarget":"codex"}`, "")
	f.send(collectionMsg("old-default"), "forward")
	first := tickSent(f)
	// Unlike an explicit worktree, defaultTarget alone used to permit
	// a full projection, with no worktree field on a submitted task.
	tree, err := f.z.projectHostTargets(true, true, true, false)
	if err != nil {
		t.Fatal(err)
	}
	m, err := checkHostFiles(tree)
	if err != nil || m.Targets || len(m.Replay) != 0 {
		t.Fatal("not a legacy materialized backup", m, err)
	}
	var idx nativeIndex
	if err := json.Unmarshal(tree[hostRouteIndex("ws02")], &idx); err != nil {
		t.Fatal(err)
	}
	for _, task := range idx.Tasks {
		if task.Worktree != "" {
			t.Fatal("legacy projection leaked the new worktree field")
		}
	}
	z, err := readHostSnapshot(t.Context(), tree)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(z.close)
	g := &collectionFlow{t, z}
	g.restart()
	checkCollected(t, tickCollected(g, 1, observedTurn(first, "answer", "收到")), first, "completed", "wait", "after")
}

func rejectNativeConnection(t *testing.T, tree wxbridge.BridgeTree) {
	t.Helper()
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dest")
	if err := tree.WriteNew(src); err != nil {
		t.Fatal(err)
	}
	if transferBridge(t.Context(), "bridge-import", src, dst, io.Discard) == nil {
		t.Fatal("invalid configuration accepted")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("target modified")
	}
}

func TestNativeConnectionUnindexed(t *testing.T) {
	// A real config can specify a default on a two-agent table. An existing
	// roster choice still wins if that agent remains available.
	tree := wxbridge.BridgeTree{
		nativeControl: []byte(`{"contacts":[{"name":"主控","agent":"claude"}]}`),
		nativeRoot + "config.json": []byte(`{"worktree":"name:common","defaultTarget":"codex","targets":{
			"claude":{"environment":"ws01"},
			"codex":{"environment":"ws01","terminal":"codex","agent":"codex","command":"codex","mode":"own","worktree":"branch:private"}
		}}`),
		nativeRoot + "queue/claude.json": []byte(`[{"id":"old","at":1700000000,"text":"消息","state":"queued"}]`),
	}
	f := nativeStoreFlow(t, nativeFresh(t, tree))
	f.restart()
	checkNativeTarget(f, "ext-claude", "ws01", "worktree", "name:common")
	checkNativeTarget(f, "ext-codex", "ws01", "target", "branch:private")
	if len(f.z.queue.Pending()) != 1 || f.z.wechat.ChatState()[0].Agent != "claude" {
		t.Fatal("lost queue or changed an authorized roster selection")
	}
}

func TestNativeConnectionManagedPairs(t *testing.T) {
	f := collectionStart(t, true)
	f.create(`{"name":"甲工作区","user":"alpha","cpus":1,"memoryMB":2048}`, "ws01")
	f.create(`{"name":"甲通讯区","role":"comm","target":"ws01","user":"alpha_comm"}`, "ws02")
	nativeConnection(f, `{"targets":{"claude":{"environment":"ws01","worktree":"name:alpha"}}}`, "")
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"乙工作区","user":"beta","cpus":1,"memoryMB":2048}`, "ws03")
	f.create(`{"name":"乙通讯区","role":"comm","target":"ws03","user":"beta_comm"}`, "ws04")
	nativeConnection(f, `{"targets":{"claude":{"environment":"ws03","worktree":"name:beta"}}}`, "")
	for _, backup := range []bool{false, true} {
		g := hostCycle(t, f, backup)
		checkNativeTarget(g, "ext-claude", "ws03", "target", "name:beta")
		g.panel("POST", "/ws04/stop", "", 200)
		g.panel("POST", "/ws02/start", "", 200)
		g.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
		g.restart()
		checkNativeTarget(g, "ext-claude", "ws01", "target", "name:alpha")
		g.panel("POST", "/ws02/orcalink", `{"on":false}`, 200)
		g.reject(nativeTarget("ext-claude"))
	}
	tree, err := f.z.hostFiles(false)
	if err != nil {
		t.Fatal(err)
	}
	// Remove digest indexes so this exercises the assignment check itself.
	delete(tree, wxbridge.HostIndexFile)
	delete(tree, hostRouteIndex("ws02"))
	delete(tree, hostRouteIndex("ws04"))
	baseline, err := readHostSnapshot(t.Context(), tree)
	if err != nil {
		t.Fatal("host without indexes rejected before substituting the config", err)
	}
	baseline.close()
	tree["home/beta_comm/.wxbridge/config.json"] = tree["home/alpha_comm/.wxbridge/config.json"]
	if z, err := readHostSnapshot(t.Context(), tree); err == nil {
		z.close()
		t.Fatal("accepted another managed workspace's configuration")
	}
}

func TestNativeConnectionRefusals(t *testing.T) {
	for name, cfg := range map[string]string{
		"cross-workspace": `{"targets":{"codex":{"environment":"ws02"}}}`,
		"unknown-alias":   `{"defaultTarget":"other","targets":{"review":{"environment":"ws01"}}}`,
		"command":         `{"targets":{"codex":{"environment":"ws01","command":"custom-launcher"}}}`,
		"wrong-agent":     `{"targets":{"codex":{"environment":"ws01","agent":"claude"}}}`,
		"wrong-terminal":  `{"targets":{"codex":{"environment":"ws01","terminal":"claude"}}}`,
		"bad-worktree":    `{"worktree":"unknown:directory"}`,
		"empty-worktree":  `{"worktree":""}`,
		"wrong-default":   `{"defaultTarget":"other"}`,
		"duplicate-field": `{"targets":{"codex":{"environment":"ws01","environment":"ws01"}}}`,
		"case-alias":      `{"targets":{"codex":{"environment":"ws01"},"CODEX":{"environment":"ws01"}}}`,
		"pending-claude":  `{"targets":{"codex":{"environment":"ws01","worktree":"name:primary"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			tree := wxbridge.BridgeTree{
				nativeControl:              []byte(`{"contacts":[{"name":"主控","agent":"claude"}]}`),
				nativeRoot + "config.json": []byte(cfg),
			}
			if name == "pending-claude" {
				tree[nativeRoot+"queue/claude.json"] = []byte(`[{"id":"old","at":1700000000,"text":"消息","state":"queued"}]`)
			}
			rejectNativeConnection(t, tree)
		})
	}
}
