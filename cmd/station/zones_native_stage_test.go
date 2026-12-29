package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"path"
	"reflect"
	"strings"
	"testing"
	"time"
	"wscompute/wxbridge"
)

func startNativeStage(t *testing.T) *collectionFlow {
	t.Helper()
	f := collectionStart(t, false)
	f.send(directoryPut("报告.txt", "原稿"), "workspace-output")
	scanOutputs(f, 2)
	r := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if r["to"] != "主控" || string(r["attachment"].(*labFile).Data) != "原稿" {
		t.Fatal(r)
	}
	return f
}

func TestNativeStageReloadAndReplacement(t *testing.T) {
	f := startNativeStage(t)
	f.send(directoryPut("报告.txt", "修改稿"), "workspace-output")
	tree, e := f.z.nativeSnapshot()
	if e != nil {
		t.Fatal(e)
	}
	rows, e := nativeList[nativeReply](tree[nativeRoot+"sendq.json"], 256)
	if e != nil || len(rows) != 1 || rows[0].Kind != "file" || len(rows[0].ID) != 12 || rows[0].Text != "报告.txt" {
		t.Fatal(rows, e)
	}
	name := nativeStageRoot + path.Base(path.Dir(rows[0].Path)) + "/报告.txt"
	if string(tree[name]) != "原稿" || string(tree[nativeOutputRoot+"报告.txt"]) != "修改稿" {
		t.Fatal("wrong copy")
	}
	for _, g := range []*collectionFlow{nativeStoreFlow(t, nativeFresh(t, tree)), hostCycle(t, f, false), hostCycle(t, f, true)} {
		g.restart()
		r := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
		if string(r["attachment"].(*labFile).Data) != "原稿" {
			t.Fatal("replacement modified queued file")
		}
		g.send(zoneInput{Op: "ack", ID: r["id"].(string)}, "ack")
		outputState(g, "报告.txt", "pending")
		scanOutputs(g, 2)
		next := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
		if string(next["attachment"].(*labFile).Data) != "修改稿" || next["id"] == r["id"] {
			t.Fatal("same-name publication suppressed")
		}
		g.send(zoneInput{Op: "ack", ID: next["id"].(string)}, "ack")
		g.restart()
		scanOutputs(g, 3)
		g.reject(zoneInput{Op: "dispatch-peek"})
		outputState(g, "报告.txt", "sent")
	}
}

func TestNativeStageReceiptAfterRestart(t *testing.T) {
	f := startNativeStage(t)
	g := hostCycle(t, f, false)
	peek := zoneInput{Op: "dispatch-peek"}
	first := g.send(peek, "notice")
	g.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	g.reject(peek)
	g.reject(zoneInput{Op: "ack", ID: first["id"].(string)})
	g.send(zoneInput{Op: "file-link"}, "file-link")
	g.restart()
	if !reflect.DeepEqual(first, g.send(peek, "notice")) {
		t.Fatal("queued item changed")
	}
	g.send(zoneInput{Op: "ack", ID: first["id"].(string)}, "ack")
	g = hostCycle(t, g, false)
	again := g.send(dispatchMsg("again", "/取 报告.txt"), "reply")
	receipt := again["receipt"].(string)
	if string(again["attachment"].(*labFile).Data) != "原稿" {
		t.Fatal("directory publication missing")
	}
	g = hostCycle(t, g, false)
	confirm := zoneInput{Op: "verify-delivery", ID: receipt, Delivery: []wxbridge.ChatEvidence{{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}}}}}
	g.send(confirm, "ack")
	g.reject(confirm)
	g.restart()
	g.reject(confirm)
	r := g.send(dispatchMsg("journal", "/文件"), "reply")["text"].(string)
	if strings.Count(r, "已发出") != 2 {
		t.Fatal(r)
	}
	if other := g.send(dispatchMsg("new", "/取 报告.txt"), "reply"); other["receipt"] == receipt {
		t.Fatal("reused consumed receipt")
	}
	g.reject(confirm)
}

func TestNativeStageColdStartCleanup(t *testing.T) {
	f := startNativeStage(t)
	tree, e := f.z.nativeSnapshot()
	if e != nil {
		t.Fatal(e)
	}
	var idx nativeIndex
	if json.Unmarshal(tree["snapshot.json"], &idx) != nil {
		t.Fatal("index")
	}
	for id, v := range idx.Stages {
		v.At = idx.At.Add(-24*time.Hour - time.Second)
		idx.Stages[id] = v
	}
	tree["snapshot.json"] = nativeJSON(idx)
	g := nativeStoreFlow(t, nativeFresh(t, tree))
	note := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if note["kind"] != "delivery-issue" || note["attachment"] != nil {
		t.Fatal(note)
	}
	g.send(zoneInput{Op: "ack", ID: note["id"].(string)}, "ack")
	g.restart()
	g.reject(zoneInput{Op: "dispatch-peek"})
}

func TestNativeStageRejectMismatch(t *testing.T) {
	f := startNativeStage(t)
	tree, e := f.z.nativeSnapshot()
	if e != nil {
		t.Fatal(e)
	}
	items, _ := nativeList[nativeReply](tree[nativeRoot+"sendq.json"], 256)
	base := items[0]
	for key, edit := range map[string]func(*nativeReply){
		"misdirected": func(n *nativeReply) { n.To = "其他人" },
		"image":       func(n *nativeReply) { n.Media = "image" },
		"path":        func(n *nativeReply) { n.Path = "/tmp/报告.txt" },
		"wrong-queue": func(n *nativeReply) { n.Kind = "notice" },
		"target":      func(n *nativeReply) { n.Target = "codex" },
		"missing-id":  func(n *nativeReply) { n.ID = "" },
	} {
		t.Run(key, func(t *testing.T) {
			cp := maps.Clone(tree)
			delete(cp, "snapshot.json")
			item := base
			edit(&item)
			cp[nativeRoot+"sendq.json"] = nativeJSON([]nativeReply{item})
			z, e := newZones()
			if e != nil {
				t.Fatal(e)
			}
			defer z.close()
			if z.loadBridgeSeed(&bridgeSeed{Files: cp}) == nil {
				t.Fatal("accepted inconsistent file")
			}
		})
	}
	for k, v := range tree {
		if !strings.HasPrefix(k, nativeStageRoot) && !strings.HasPrefix(k, nativeOutputRoot) {
			continue
		}
		cp := maps.Clone(tree)
		meta, e := readNativeIndex(cp)
		if e != nil {
			t.Fatal(e)
		}
		cp[k] = bytes.Repeat([]byte("q"), len(v))
		delete(cp, "snapshot.json")
		meta.seal(cp)
		z, e := newZones()
		if e != nil {
			t.Fatal(e)
		}
		z.now = meta.At
		if z.loadBridgeSeed(&bridgeSeed{Files: cp}) == nil {
			t.Fatal("binding mismatch", k)
		}
		z.close()
	}
}

func TestNativeOfferWithoutHistory(t *testing.T) {
	f := collectionStart(t, false)
	file := dispatchMsg("doc", "")
	raw := []byte("小型合成资料")
	file.Message.Attachment = &wxbridge.Attachment{Name: "样本.txt", Data: raw}
	f.send(file, "buffer")
	f.send(dispatchMsg("cap", "@codex 打包"), "buffer")
	rid := f.send(zoneInput{Op: "advance", Seconds: 4}, "flushed")["items"].([]row)[0]["id"].(string)
	f.send(zoneInput{Op: "act", Task: "ZIP打包", ID: rid}, "completed")
	scanOutputs(f, 1)
	notice := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	offer := notice["file"].(wxbridge.FileDecision)
	if offer.Status != "offered" {
		t.Fatal("not offered", offer)
	}
	g := hostCycle(t, f, false)
	peek := zoneInput{Op: "dispatch-peek"}
	text := g.send(peek, "notice")
	if text["kind"] != "answer" || text["to"] != "主控" {
		t.Fatal(text)
	}
	g.send(zoneInput{Op: "ack", ID: text["id"].(string)}, "ack")
	next := g.send(peek, "notice")
	if next["kind"] != "output" || !strings.Contains(next["parts"].([]string)[0], offer.Name) {
		t.Fatal(next)
	}
	g.send(zoneInput{Op: "ack", ID: next["id"].(string)}, "ack")
	g = hostCycle(t, g, false)
	g.reject(peek)
	claim := g.send(dispatchMsg("get", "/取 "+offer.Name), "reply")
	checkPackedResult(t, claim["attachment"].(*labFile).Data, raw)
	g = hostCycle(t, g, false)
	if len(g.z.slots) > 0 || len(g.z.offers) > 0 || len(g.z.claims) != 1 {
		t.Fatal("reused station or lost receipt")
	}
	again := g.send(dispatchMsg("again", "/取 "+offer.Name), "reply")
	if again["attachment"] != nil {
		t.Fatal("duplicate offer")
	}
	q := zoneInput{Op: "verify-delivery", ID: claim["receipt"].(string), Delivery: []wxbridge.ChatEvidence{{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}}}}}
	g.send(q, "ack")
	g.restart()
	g.reject(q)
}

func TestNativeStageAllocationGap(t *testing.T) {
	f := collectionStart(t, true)
	f.create(`{"name":"甲工作区"}`, "ws01")
	f.create(`{"name":"甲通讯区","role":"comm","target":"ws01"}`, "ws02")
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"乙工作区"}`, "ws03")
	f.create(`{"name":"乙通讯区","role":"comm","target":"ws03"}`, "ws04")
	f.panel("POST", "/ws02/destroy", `{"name":"甲通讯区","deleteHome":true}`, 200)
	issue := func(g *collectionFlow) string {
		g.send(zoneInput{Op: "file-link"}, "file-link")
		if !g.z.outbound.RestoreSequence(1) {
			t.Fatal("seed sequence")
		}
		return g.z.registerClaim("主控", "报告.txt", "file-1")
	}
	old := issue(f)
	g := hostCycle(t, f, false)
	if g.z.allocation != 1 || g.z.serial != 2 {
		t.Fatal("allocation gap was collapsed", g.z.allocation, g.z.serial)
	}
	g.panel("POST", "/ws04/stop", "", 200)
	g.create(`{"name":"丙通讯区","role":"comm","target":"ws01"}`, "ws02")
	current := issue(g)
	if old == current {
		t.Fatal("receipt reused", old)
	}
	g = hostCycle(t, g, false)
	q := zoneInput{Op: "verify-delivery", ID: old, Delivery: []wxbridge.ChatEvidence{{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}}}}}
	g.reject(q)
	g.panel("POST", "/ws02/stop", "", 200)
	g.panel("POST", "/ws04/start", "", 200)
	g.send(zoneInput{Op: "use-comm", ID: "ws04"}, "using")
	g.send(q, "ack")
	g.reject(q)
}
func TestNativeStageStoppedAllocation(t *testing.T) {
	f := startNativeStage(t)
	f.panel("POST", "/ws02/stop", "", 200)
	g := hostCycle(t, f, false)
	peek := zoneInput{Op: "dispatch-peek"}
	g.reject(peek)
	g.panel("POST", "/ws02/start", "", 200)
	g.restart()
	note := g.send(peek, "notice")
	if string(note["attachment"].(*labFile).Data) != "原稿" {
		t.Fatal("staged data changed")
	}
	g.send(zoneInput{Op: "ack", ID: note["id"].(string)}, "ack")
	g.reject(peek)
}

func TestOldFileBackupProjection(t *testing.T) {
	f := startNativeStage(t)
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 8
	}
	tree, e := f.z.projectHost(true, false)
	if e != nil {
		t.Fatal(e)
	}
	g, e := readHostSnapshot(t.Context(), tree)
	if e != nil {
		t.Fatal(e)
	}
	defer g.close()
	n := (&collectionFlow{t, g}).send(zoneInput{Op: "dispatch-peek"}, "notice")
	if string(n["attachment"].(*labFile).Data) != "原稿" {
		t.Fatal(n)
	}
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 9
	}
	altered, e := f.z.projectHost(true, false)
	if e != nil {
		t.Fatal(e)
	}
	if z, e := readHostSnapshot(t.Context(), altered); e == nil {
		z.close()
		t.Fatal("accepted legacy projection on new records")
	}
}
