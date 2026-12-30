package main

import (
	"encoding/json"
	"maps"
	"testing"
	"time"

	"wscompute/wxbridge"
)

const (
	rootTurns   = nativeRoot + "turns.json"
	secondTurns = nativeRoot + "peers/2/turns.json"
	groupTurns  = nativeRoot + "peers/g1/turns.json"
)

func turnsRoster(names ...string) zoneInput {
	contacts := []row{}
	for _, name := range names {
		contacts = append(contacts, row{"name": name})
	}
	return zoneInput{Op: "roster", Roster: nativeJSON(row{
		"contacts": contacts,
		"groups":   []row{{"name": "项目组", "agent": "codex", "self": "助手", "members": []string{"张三"}}},
	})}
}

func turnsSnapshot(f *collectionFlow) wxbridge.BridgeTree {
	f.t.Helper()
	tree, err := f.z.nativeSnapshot()
	if err != nil {
		f.t.Fatal(err)
	}
	return tree
}

func checkTurnRow(t *testing.T, raw []byte, agent string, start, end int64) {
	t.Helper()
	var rows []struct {
		Target string
		Start  float64
		End    *float64
	}
	if json.Unmarshal(raw, &rows) != nil || len(rows) != 1 || rows[0].Target != agent || rows[0].Start != float64(start) ||
		(end == 0) != (rows[0].End == nil) || end != 0 && *rows[0].End != float64(end) {
		t.Fatalf("unexpected turns.json: %s", raw)
	}
}

func answerTurn(f *collectionFlow, name, id string) {
	f.t.Helper()
	in := collectionMsg(id)
	in.Message.Title = name
	request := f.send(in, "forward")
	f.send(zoneInput{Op: "act", ID: request["id"].(string), Answer: "已完成"}, "completed")
	f.confirm(f.send(zoneInput{Op: "peek"}, "outbox"))
}

func TestNativeTurnsAfterReply(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	if tree := turnsSnapshot(f); tree[rootTurns] != nil || tree[secondTurns] != nil {
		t.Fatal("invented activity")
	}
	answerTurn(f, "乙方", "from-second")
	f.send(turnsRoster("乙方", "主控"), "roster")
	tree := turnsSnapshot(f)
	if tree[rootTurns] != nil {
		t.Fatal("moved the turn to primary contact")
	}
	checkTurnRow(t, tree[secondTurns], "codex", f.z.now.Unix(), f.z.now.Unix())
	for _, g := range []*collectionFlow{nativeStoreFlow(t, nativeFresh(t, tree)), hostCycle(t, f, false), hostCycle(t, f, true)} {
		g.restart()
		g.send(zoneInput{Op: "advance", Seconds: 60}, "flushed")
		g.send(directoryPut("恰好.txt", "on time"), "workspace-output")
		g.send(zoneInput{Op: "advance", Seconds: 1}, "flushed")
		g.send(directoryPut("已过.txt", "too late"), "workspace-output")
		scanOutputs(g, 2)
		out := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
		if out["kind"] != "output" || out["to"] != "乙方" || out["attachment"].(*labFile).Name != "恰好.txt" {
			t.Fatal(out)
		}
		outputState(g, "已过.txt", "unclaimed")
		g.send(zoneInput{Op: "ack", ID: out["id"].(string)}, "ack")
		g.reject(zoneInput{Op: "dispatch-peek"})
	}
}

func TestNativeTurnsWaitingAndMissing(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	r := f.send(collectionMsg("waiting"), "forward")
	f.send(assistCommand(r["id"].(string), ""), "assistant")
	tree := turnsSnapshot(f)
	checkTurnRow(t, tree[rootTurns], "codex", f.z.now.Unix(), 0)
	for _, mode := range []string{"waiting", "missing", "empty"} {
		t.Run(mode, func(t *testing.T) {
			cp := maps.Clone(tree)
			if mode != "waiting" {
				// Keep a deterministic epoch even for the older projection.
				meta, err := readNativeIndex(cp)
				if err != nil {
					t.Fatal(err)
				}
				delete(cp, "snapshot.json")
				delete(cp, rootTurns)
				delete(meta.Hashes, rootTurns)
				if mode == "empty" {
					cp[rootTurns] = []byte("[]")
				}
				meta.seal(cp)
			}
			g := nativeStoreFlow(t, nativeFresh(t, cp))
			g.restart()
			g.send(zoneInput{Op: "advance", Seconds: 70}, "flushed")
			raw := turnsSnapshot(g)[rootTurns]
			if mode == "empty" {
				if string(raw) != "[]" || g.z.activity.ActiveAt("主控", g.z.now.UnixNano(), g.z.now) {
					t.Fatal("empty ledger turned into new activity")
				}
				return
			}
			checkTurnRow(t, raw, "codex", f.z.now.Unix(), 0)
			if !g.z.activity.ActiveAt("主控", g.z.now.UnixNano(), g.z.now) {
				t.Fatal("sent turn closed early")
			}
			req := g.z.queue.Pending()[0]
			g.send(assistCommand(req.ID, "结束当前任务"), "assistant")
			checkTurnRow(t, turnsSnapshot(g)[rootTurns], "codex", f.z.now.Unix(), g.z.now.Unix())
		})
	}
}

func TestNativeTurnsGroupNotRecipient(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	r := f.send(inflightGroupInput(), "forward")
	id := r["id"].(string)
	f.send(assistCommand(id, ""), "assistant")
	checkTurnRow(t, turnsSnapshot(f)[groupTurns], "codex", f.z.now.Unix(), 0)
	f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
	f.send(assistCommand(id, "群内处理完毕"), "assistant")
	f.confirm(f.send(zoneInput{Op: "peek"}, "outbox"))
	tree := turnsSnapshot(f)
	checkTurnRow(t, tree[groupTurns], "codex", f.z.now.Unix()-2, f.z.now.Unix())
	g := nativeStoreFlow(t, nativeFresh(t, tree))
	g.restart()
	g.send(directoryPut("群聊期间.txt", "no private owner"), "workspace-output")
	scanOutputs(g, 2)
	g.reject(zoneInput{Op: "dispatch-peek"})
	outputState(g, "群聊期间.txt", "unclaimed")
}

func TestNativeTurnsAmbiguousAndRevoke(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	answerTurn(f, "主控", "alpha")
	answerTurn(f, "乙方", "beta")
	g := nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))
	g.send(directoryPut("两人.txt", "ambiguous"), "workspace-output")
	scanOutputs(g, 2)
	outputState(g, "两人.txt", "ambiguous")
	for _, name := range []string{"主控", "乙方"} {
		n := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
		if n["to"] != name || n["attachment"] != nil || n["file"].(wxbridge.FileDecision).Status != "ambiguous" {
			t.Fatal(n)
		}
		g.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	}
	g.send(turnsRoster("主控"), "roster")
	g.send(turnsRoster("主控", "乙方"), "roster")
	g.restart()
	if g.z.activity.ActiveAt("乙方", g.z.now.UnixNano(), g.z.now) || turnsSnapshot(g)[secondTurns] != nil {
		t.Fatal("restored withdrawn contact's turns")
	}
	g.send(directoryPut("新文件.txt", "only primary"), "workspace-output")
	scanOutputs(g, 2)
	if n := g.send(zoneInput{Op: "dispatch-peek"}, "notice"); n["to"] != "主控" || n["attachment"].(*labFile).Name != "新文件.txt" {
		t.Fatal(n)
	}
}

func TestNativeTurnsNoCrossRoute(t *testing.T) {
	f := collectionStart(t, true)
	f.create(`{"name":"工作甲"}`, "ws01")
	f.create(`{"name":"通讯甲","role":"comm","target":"ws01"}`, "ws02")
	f.send(turnsRoster("主控", "乙方"), "roster")
	f.send(zoneInput{Op: "file-link"}, "file-link")
	answerTurn(f, "乙方", "first")
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"工作乙"}`, "ws03")
	f.create(`{"name":"通讯乙","role":"comm","target":"ws03"}`, "ws04")
	f.send(turnsRoster("主控", "乙方"), "roster")
	f.send(zoneInput{Op: "file-link"}, "file-link")
	g := hostCycle(t, f, false)
	g.send(directoryPut("第二分区.txt", "other allocation"), "workspace-output")
	scanOutputs(g, 2)
	g.reject(zoneInput{Op: "dispatch-peek"})
	outputState(g, "第二分区.txt", "unclaimed")
	g.panel("POST", "/ws04/stop", "", 200)
	g.panel("POST", "/ws02/start", "", 200)
	g.restart()
	g.send(directoryPut("第一分区.txt", "original allocation"), "workspace-output")
	scanOutputs(g, 2)
	if n := g.send(zoneInput{Op: "dispatch-peek"}, "notice"); n["to"] != "乙方" || n["attachment"].(*labFile).Name != "第一分区.txt" {
		t.Fatal(n)
	}
}

func TestNativeTurnsNoQueueAndBadFiles(t *testing.T) {
	base := wxbridge.BridgeTree{
		nativeControl: turnsRoster("主控", "乙方").Roster,
		rootTurns:     []byte(`[{"target":"codex","start":1699999999,"end":null}]`),
	}
	z, err := newZones()
	if err != nil {
		t.Fatal(err)
	}
	defer z.close()
	z.now = time.Unix(1700000000, 0).UTC()
	if err = z.loadBridgeSeed(&bridgeSeed{Files: base}); err != nil {
		t.Fatal(err)
	}
	tree, err := z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	checkTurnRow(t, tree[rootTurns], "codex", 1699999999, z.now.Unix())
	for _, bad := range []struct{ path, raw string }{
		{nativeRoot + "peers/3/turns.json", "[]"},
		{nativeRoot + "peers/1/turns.json", "[]"},
		{groupTurns, `[{"target":"claude","start":1699999999}]`},
		{rootTurns, `[{"target":"ext-codex-2","start":1699999999}]`},
		{rootTurns, `[{"target":"codex","start":1700000001}]`},
		{rootTurns, `[{"target":"codex","start":1699999999,"start":1700000000}]`},
	} {
		cp := maps.Clone(base)
		cp[bad.path] = []byte(bad.raw)
		b := collectionStart(t, false)
		if b.z.loadBridgeSeed(&bridgeSeed{Files: cp}) == nil {
			t.Fatal("accepted unexpected turns", bad.path, bad.raw)
		}
	}
}

func TestPendingCandidatesAcrossImports(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	answerTurn(f, "乙方", "first")
	scanOutputs(f, 1)
	f.send(directoryPut("未定.txt", "pending"), "workspace-output")
	tree := turnsSnapshot(f)
	meta, err := readNativeIndex(tree)
	if err != nil || len(meta.Outputs) != 1 || len(meta.Outputs[0].Candidates) != 2 || meta.Outputs[0].Owners != nil {
		t.Fatal("export settled a pending file", err)
	}
	for _, g := range []*collectionFlow{nativeStoreFlow(t, nativeFresh(t, tree)), hostCycle(t, f, false), hostCycle(t, f, true), f} {
		g.send(zoneInput{Op: "advance", Seconds: 1}, "flushed")
		answerTurn(g, "主控", "second")
		scanOutputs(g, 2)
		outputState(g, "未定.txt", "ambiguous")
		for _, peer := range []string{"主控", "乙方"} {
			n := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
			if n["to"] != peer || n["attachment"] != nil || n["file"].(wxbridge.FileDecision).Status != "ambiguous" {
				t.Fatal(n)
			}
			g.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
		}
		g.restart()
		g.reject(zoneInput{Op: "dispatch-peek"})
	}
}

func TestPendingCandidateRosterIsFrozen(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	f.send(directoryPut("未定.txt", "draft"), "workspace-output")
	f.send(turnsRoster("丙方", "乙方", "主控"), "roster")
	g := hostCycle(t, f, false)
	answerTurn(g, "丙方", "later")
	scanOutputs(g, 2)
	outputState(g, "未定.txt", "unclaimed")
	g.reject(zoneInput{Op: "dispatch-peek"})
	h := hostCycle(t, f, false)
	h.send(turnsRoster("主控", "丙方"), "roster")
	h.send(turnsRoster("主控", "乙方", "丙方"), "roster")
	answerTurn(h, "主控", "later")
	scanOutputs(h, 2)
	outputState(h, "未定.txt", "revoked")
	h.reject(zoneInput{Op: "dispatch-peek"})
}

func TestPendingIndexRejectsConflicts(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	answerTurn(f, "乙方", "first")
	f.send(directoryPut("未定.txt", "synthetic"), "workspace-output")
	original := turnsSnapshot(f)
	for _, edit := range []func(*nativeOutput){
		func(v *nativeOutput) { v.Candidates = []string{"主控", "主控"} },
		func(v *nativeOutput) { v.Candidates = []string{"其他"} },
		func(v *nativeOutput) { v.Candidates = []string{"项目组"} },
		func(v *nativeOutput) { v.Owners = []string{"乙方"} },
		func(v *nativeOutput) { v.State = "sent" },
		func(v *nativeOutput) { v.Once = true },
		func(v *nativeOutput) { v.Claim = "claim-1-file-1" },
		func(v *nativeOutput) { v.ModifiedNS++ },
	} {
		tree := maps.Clone(original)
		idx, err := readNativeIndex(tree)
		if err != nil {
			t.Fatal(err)
		}
		edit(&idx.Outputs[0])
		tree["snapshot.json"] = nativeJSON(idx)
		b := collectionStart(t, false)
		if b.z.loadBridgeSeed(&bridgeSeed{Files: tree}) == nil {
			t.Fatal("invalid candidates accepted", idx.Outputs[0])
		}
	}
}

func TestLegacyPendingOwnerCannotExpand(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	answerTurn(f, "乙方", "first")
	f.send(directoryPut("旧版.txt", "legacy"), "workspace-output")
	tree := turnsSnapshot(f)
	idx, err := readNativeIndex(tree)
	if err != nil {
		t.Fatal(err)
	}
	idx.Outputs[0].Candidates = nil
	idx.Outputs[0].Owners = []string{"乙方"}
	tree["snapshot.json"] = nativeJSON(idx)
	g := nativeStoreFlow(t, nativeFresh(t, tree))
	answerTurn(g, "主控", "late")
	scanOutputs(g, 2)
	outputState(g, "旧版.txt", "unclaimed")
	g.reject(zoneInput{Op: "dispatch-peek"})
}
