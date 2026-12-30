package main

import (
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"wscompute/wxbridge"
)

// The result digests are from the revision-9 executable, using synthetic
// observations only. Do not regenerate them through the current handlers.
func recordedConnectionV9(t *testing.T, q zoneInput, result string) zoneRecord {
	t.Helper()
	digest, err := hex.DecodeString(result)
	if err != nil || len(digest) != 32 {
		t.Fatal("invalid fixture fingerprint")
	}
	return zoneRecord{Dispatch: true, Revision: 9, Request: q, Result: [32]byte(digest)}
}

func replayConnectionHistory(t *testing.T, h *zoneHistory) (*collectionFlow, error) {
	t.Helper()
	snapshot, err := h.checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	z, err := restoreZones(t.Context(), snapshot["snapshot"].([]byte))
	if err != nil {
		return nil, err
	}
	t.Cleanup(z.close)
	if z.legacyConnection || z.replaying {
		t.Fatal("replay compatibility leaked into a live session")
	}
	return &collectionFlow{t, z}, nil
}

func recordedConnectionTick(t *testing.T, input bridgeTickInput, result string) zoneRecord {
	t.Helper()
	return recordedConnectionV9(t, zoneInput{Op: "bridge-tick", Tick: &input}, result)
}

const oldDefaultEngine = `{"targets":{"codex":{"environment":"ws01","worktree":"name:primary"}}}`

func TestZoneConnectionRevision9PendingAndClock(t *testing.T) {
	restart := func(raw string) bridgeTickInput {
		return bridgeTickInput{Connection: &bridgeConnectionInput{Restart: true, Config: json.RawMessage(raw)}}
	}
	const rejected = "7d242f050e0119dac02941137f2ef891fc3c2d2d1b66cddddd44884c5acac3c5"
	const ready = "4cc7e70bea659b0f124fcca03c9d05e161b0b4f5d041ba1c5b5324a7c4a35705"
	const id = "req-000000000002"
	h := &zoneHistory{Version: 1, Epoch: time.Unix(1700000000, 0).UTC(), Events: []zoneRecord{
		recordedConnectionTick(t, bridgeTickInput{Connection: &bridgeConnectionInput{Environments: []string{}}}, "b4e4536aabff70b9c8e3b7221e116a5441a443e62524e92bf48de68dbaec7822"),
		recordedConnectionTick(t, bridgeTickInput{ElapsedMS: 60999}, "a183ebee96484bdd6e3006593dc32defb1e8e33d7ac9c81dcab4f7e85f54f36b"),
		recordedConnectionTick(t, bridgeTickInput{ElapsedMS: 30000, Connection: &bridgeConnectionInput{Environments: []string{"ws01"}}}, "4915e8cb25bd62dd2cc65c7221eabce2a5ef8a63b82145ac7003534b78027e23"),
		recordedConnectionTick(t, bridgeTickInput{ElapsedMS: 1}, ready),
		recordedConnectionTick(t, restart(`{"targets":{"review":{"environment":"ws01"}}}`), rejected),
		recordedConnectionTick(t, restart(`{"targets":{"codex":{"environment":"ws01","mode":"attach"}}}`), rejected),
		recordedConnectionTick(t, restart(oldDefaultEngine), ready),
		recordedConnectionV9(t, assistMessage("pre", "旧消息"), "995598fe8e5b1591e438a7bce3aeb11dff52695ca07a9f78f80a0b7a8974d84f"),
		recordedConnectionV9(t, assistCommand(id, ""), "d9d7618cd1f714d54711727ab96fc3743e384fd828a056638484f61f2a05f1dc"),
	}}
	f, err := replayConnectionHistory(t, h)
	if err != nil {
		t.Fatal(err)
	}
	if f.z.turns[id].choice.Agent != "codex" || f.z.terminalTrees[f.z.turns[id].session].engine != "codex" {
		t.Fatal("a submitted turn changed engines while upgrading")
	}
	portable, err := f.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, copy := range []*collectionFlow{nativeStoreFlow(t, nativeFresh(t, portable)), hostCycle(t, f, false), hostCycle(t, f, true)} {
		heads := copy.z.queue.Pending()
		if len(heads) != 1 || copy.z.turns[heads[0].ID].choice.Agent != "codex" {
			t.Fatal("old engine changed when exported", heads)
		}
	}
	// A fresh observation cannot move this pending receipt to Claude.
	nativeConnection(f, oldDefaultEngine, "bad-targets")
	f.reject(assistCommand(id, "错误目标"))
	nativeConnection(f, `{"targets":{"codex":{"environment":"ws01","agent":"codex","worktree":"name:primary"}}}`, "")
	got := f.send(assistCommand(id, "完成"), "assistant")
	if got["next"] != "completed" || got["handle"] != "term_fixture-0000000000000001" {
		t.Fatal(got)
	}
	nativeConnection(f, nativeAliasConfig, "")
	if r := f.send(assistMessage("after", "@review 新消息"), "forward"); r["thread"] != "ext-review" {
		t.Fatal(r)
	}
	f.restart()
	if f.z.history.Events[8].Revision != 9 || f.z.history.Events[9].Revision != zoneRevision {
		t.Fatal("incorrect event version across upgrade")
	}
	h.Events[2].Result[0] ^= 1
	if _, err := replayConnectionHistory(t, h); err == nil {
		t.Fatal("legacy replay skipped result validation")
	}
}

func TestZoneConnectionRevision9Nonmember(t *testing.T) {
	const title = "项目组(3)"
	const previous = "@助手 先前记录"
	view := loopView(title, previous, "@助手 非成员")
	view.Rows[1].Sender = "未登记"
	h := &zoneHistory{Version: 1, Epoch: time.Unix(1700000000, 0).UTC(), Events: []zoneRecord{
		recordedConnectionTick(t, bridgeTickInput{Connection: &bridgeConnectionInput{Environments: []string{}}, Screen: loopView("主控", "先前记录")}, "2787455647248ee8ce696b59ce580bf06290014b9e51385b20eb7ea8435d87c3"),
		recordedConnectionTick(t, bridgeTickInput{ElapsedMS: 1, Screen: loopView(title, previous)}, "9794715b0a3bdb0a25c04703e896e8d66d7967bf881dd224ef3afd67ea2d8d8b"),
		recordedConnectionTick(t, bridgeTickInput{ElapsedMS: 4, Screen: view}, "a6268b82a64e7d838aa79f95071c1d0d8c5bb43bf9700d181200648decfe7d48"),
	}}
	f, err := replayConnectionHistory(t, h)
	if err != nil {
		t.Fatal(err)
	}
	next := loopView(title, previous, "@助手 非成员", "@助手 新人")
	next.Rows[1].Sender = "未登记"
	next.Rows[2].Sender = "未授权"
	items := f.tick(bridgeTickInput{ElapsedMS: 1, Screen: next})["items"].([]row)
	if len(items) != 1 || items[0]["action"] != "drop" || items[0]["reason"] != "not-member" {
		t.Fatal("did not switch back to current rules", items)
	}
	f.restart()
	if len(f.z.turns) != 0 || len(f.z.dispatch.notes) != 0 {
		t.Fatal("unregistered sender reached a route")
	}
}

func TestZoneConnectionSeedRevision(t *testing.T) {
	epoch := time.Unix(1700000000, 0).UTC()
	seed := &bridgeSeed{Files: wxbridge.BridgeTree{
		nativeControl:              []byte(`{"contacts":[{"name":"主控","agent":"claude"}]}`),
		nativeRoot + "config.json": []byte(oldDefaultEngine),
	}}
	for _, tc := range []struct {
		version uint8
		engine  string
	}{{0, "codex"}, {10, "claude"}} {
		f, err := replayConnectionHistory(t, &zoneHistory{Version: 1, Bridge: seed, Epoch: epoch, SeedRevision: tc.version})
		if err != nil {
			t.Fatal(err)
		}
		projected, err := f.z.hostFiles(false)
		if err != nil {
			t.Fatal(err)
		}
		other, err := replayConnectionHistory(t, &zoneHistory{Version: 1, Host: &hostSeed{Files: projected}, Epoch: epoch, SeedRevision: tc.version})
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range []*collectionFlow{f, other} {
			g.tick(bridgeTickInput{})
			g.restart()
			out := g.send(assistMessage("fresh", "合成消息"), "forward")
			if out["thread"] != "ext-codex" || g.z.turns[out["id"].(string)].choice.Agent != tc.engine {
				t.Fatal("wrong native seed engine", tc, out)
			}
		}
	}
	seed.Files[nativeRoot+"config.json"] = []byte(nativeAliasConfig)
	if _, err := replayConnectionHistory(t, &zoneHistory{Version: 1, Bridge: seed, Epoch: epoch}); err == nil {
		t.Fatal("an unknown alias was silently enabled in an older seed")
	}
	if _, err := replayConnectionHistory(t, &zoneHistory{Version: 1, Bridge: seed, Epoch: epoch, SeedRevision: zoneRevision + 1}); err == nil {
		t.Fatal("unknown future seed revision accepted")
	}
}
