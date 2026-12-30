package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

func hostCycle(t *testing.T, f *collectionFlow, backup bool) *collectionFlow {
	t.Helper()
	tree, e := f.z.hostFiles(backup)
	if e != nil {
		t.Fatal("export", e)
	}
	dir := filepath.Join(t.TempDir(), "主机")
	if e = tree.WriteHostNew(dir); e != nil {
		t.Fatal(e)
	}
	files, e := wxbridge.ReadHostTree(dir)
	if e != nil || !maps.EqualFunc(tree, files, bytes.Equal) {
		t.Fatal("tree", e)
	}
	z, e := readHostSnapshot(t.Context(), files)
	if e != nil {
		t.Fatal("load", e)
	}
	t.Cleanup(z.close)
	// The host inventory omits empty group arrays. Verify the serialized
	// form first, then normalize only that field on detached copies.
	before, after := f.z.manager.List(), z.manager.List()
	if !bytes.Equal(nativeJSON(before), nativeJSON(after)) {
		t.Fatal("inventory bytes changed")
	}
	for i := range before {
		if len(before[i].Groups) == 0 && len(after[i].Groups) == 0 {
			before[i].Groups, after[i].Groups = nil, nil
		}
	}
	if !reflect.DeepEqual(after, before) || !maps.Equal(z.names, f.z.names) || z.comm != f.z.comm || !f.z.now.Equal(z.now) {
		t.Fatalf("inventory mismatch\n%+v\n%+v", z.manager.List(), f.z.manager.List())
	}
	next := &collectionFlow{t, z}
	next.restart()
	return next
}

func TestHostFilesAcceptedAndBatch(t *testing.T) {
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 17}, "mode")
	msg := f.send(assistMessage("begin", "检查离线示例"), "forward")
	old := f.send(assistCommand(msg["id"].(string), ""), "assistant")
	f.send(inboundMsg("file", "测试.txt", "private", 0), "buffer")
	for _, backup := range []bool{false, true} {
		g := hostCycle(t, f, backup)
		g.status("ws01", "ws02", 1, true)
		g.reject(zoneInput{Op: "mode", Mode: "manual", Sequence: 16})
		if !g.z.wechat.HasStagedBatch() || g.z.assistantHost != nil {
			t.Fatal("batch lost or premature worker")
		}
		id := g.z.queue.Pending()[0].ID
		r := g.send(zoneInput{Op: "compute", ID: id, Task: "自检"}, "completed")
		if r["slot"] != 1 {
			t.Fatal(r)
		}
		reply := g.send(zoneInput{Op: "assistant", ID: id, Assistant: &assistantInput{UseResult: true}}, "assistant")
		if old["handle"] != reply["handle"] {
			t.Fatal("handle changed")
		}
		g.restart()
		g.reject(zoneInput{Op: "compute", ID: id, Task: "自检"})
	}
}

func TestHostFilesCustomTargetsAndChannels(t *testing.T) {
	f := collectionStart(t, true)
	f.create(`{"name":"甲工作区","user":"alpha","cpus":1,"memoryMB":2048}`, "ws01")
	f.create(`{"name":"甲通讯区","role":"comm","target":"ws01","user":"alpha_comm","orcalink":false}`, "ws02")
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"乙工作区","user":"beta","cpus":1,"memoryMB":2048}`, "ws03")
	f.create(`{"name":"乙通讯区","role":"comm","target":"ws03","user":"beta_comm"}`, "ws04")
	f.send(assistMessage("other", "测试归属"), "forward")
	tree, e := f.z.hostFiles(false)
	if e != nil {
		t.Fatal(e)
	}
	if string(tree[hostControl("ws04")+"target-home"]) != "/home/beta\n" || len(tree["home/beta_comm/.wxbridge/queue/claude.json"]) == 0 {
		t.Fatal("wrong directory")
	}
	for _, backup := range []bool{false, true} {
		g := hostCycle(t, f, backup)
		g.status("ws03", "ws04", 1, true)
		g.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
		g.status("ws01", "ws02", 0, false)
		if g.z.manager.AuthorizeFiles("ws02", "ws01") == nil {
			t.Fatal("file grant inferred")
		}
		g.send(zoneInput{Op: "use-comm", ID: "ws04"}, "using")
		g.restart()
		g.status("ws03", "ws04", 1, true)
	}
}

func TestHostBackupPreservesTwoPendingReplies(t *testing.T) {
	f := collectionStart(t, true)
	f.create(`{"name":"工作甲"}`, "ws01")
	f.create(`{"name":"通讯甲","role":"comm","target":"ws01"}`, "ws02")
	_, a := f.pending("ws01", "ws02", "原答复甲")
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"工作乙"}`, "ws03")
	f.create(`{"name":"通讯乙","role":"comm","target":"ws03"}`, "ws04")
	_, b := f.pending("ws03", "ws04", "原答复乙")
	g := hostCycle(t, f, true)
	g.reject(zoneInput{Op: "ack", ID: a["id"].(string)})
	g.confirm(b)
	g.panel("POST", "/ws04/stop", "", 200)
	g.panel("POST", "/ws02/start", "", 200)
	g.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
	g.restart()
	if !reflect.DeepEqual(g.send(zoneInput{Op: "peek"}, "outbox"), a) {
		t.Fatal("wrong destination")
	}
	g.confirm(a)
}

func TestHostFileRejectsInconsistentTransfers(t *testing.T) {
	f := collectionStart(t, false)
	f.send(assistMessage("x", "合成请求"), "forward")
	tree, e := f.z.hostFiles(false)
	if e != nil {
		t.Fatal(e)
	}
	for k, change := range map[string]func(wxbridge.BridgeTree){
		"target-home": func(d wxbridge.BridgeTree) { d[hostControl("ws02")+"target-home"] = []byte("/home/ws03\n") },
		"extra":       func(d wxbridge.BridgeTree) { d["home/other/.wxbridge/pause"] = []byte{} },
		"authority": func(d wxbridge.BridgeTree) {
			d[hostControl("ws02")+"contacts.json"] = []byte(`{"contacts":[{"name":"其他","agent":"claude"}]}`)
		},
		"future": func(d wxbridge.BridgeTree) { d["study/session.bin"] = []byte("not a session") },
		"duplicate": func(d wxbridge.BridgeTree) {
			d[wxbridge.HostStateFile] = []byte(`{"version":1,"workspaces":{},"workspaces":{}}`)
		},
		"unknown": func(d wxbridge.BridgeTree) { d["var/lib/workspace-compute/ws08/stations.json"] = []byte(`{}`) },
		"unbound": func(d wxbridge.BridgeTree) { d["home/ws01/data/transfer/in/stale.txt"] = []byte("wrong user") },
		"digest": func(d wxbridge.BridgeTree) {
			d[wxbridge.HostIndexFile] = tree[wxbridge.HostIndexFile]
			delete(d, hostRouteIndex("ws02"))
		},
	} {
		t.Run(k, func(t *testing.T) {
			cp := maps.Clone(tree)
			delete(cp, wxbridge.HostIndexFile)
			change(cp)
			base := t.TempDir()
			src, dst := filepath.Join(base, "src"), filepath.Join(base, "dest")
			if e := cp.WriteHostNew(src); e != nil {
				t.Fatal(e)
			}
			if transferHost(t.Context(), "host-import", src, dst, io.Discard) == nil {
				t.Fatal("accepted")
			}
			if _, e := os.Stat(dst); !os.IsNotExist(e) {
				t.Fatal("destination created")
			}
		})
	}
}

func TestHostFilesCLI(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "源")
	ctx := context.WithValue(t.Context(), stationProcesses{}, true)
	if e := runStored(ctx, strings.NewReader("{\"op\":\"status\"}\n"), io.Discard, src); e != nil {
		t.Fatal(e)
	}
	for _, op := range []string{"host-export", "host-backup"} {
		tree, dest := filepath.Join(base, op), filepath.Join(base, op+"-dest")
		var out bytes.Buffer
		if e := transferHost(ctx, op, src, tree, &out); e != nil {
			t.Fatal(op, e)
		}
		if e := transferHost(ctx, op, src, tree, io.Discard); e == nil {
			t.Fatal("overwrote source")
		}
		if e := transferHost(ctx, "host-import", tree, dest, &out); e != nil {
			t.Fatal(op, e)
		}
		if strings.Contains(out.String(), "主控") || strings.Contains(out.String(), base) {
			t.Fatal("content leaked")
		}
		if e := os.Rename(tree, tree+"-removed"); e != nil {
			t.Fatal(e)
		}
		g := nativeStoreFlow(t, dest)
		g.status("ws01", "ws02", 0, true)
		if e := transferHost(ctx, "host-export", dest, tree, io.Discard); e == nil {
			t.Fatal("ignored lock")
		}
	}
}

func TestHostFilesStoppedQueues(t *testing.T) {
	f := collectionStart(t, true)
	f.create(`{"name":"甲工作区"}`, "ws01")
	f.create(`{"name":"甲通讯区","role":"comm","target":"ws01"}`, "ws02")
	f.send(collectionMsg("a"), "forward")
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"乙工作区"}`, "ws03")
	f.create(`{"name":"乙通讯区","role":"comm","target":"ws03"}`, "ws04")
	f.send(collectionMsg("b"), "forward")
	g := hostCycle(t, f, false)
	g.status("ws03", "ws04", 1, true)
	b := g.z.queue.Pending()[0].ID
	g.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
	g.status("ws01", "ws02", 1, false)
	a := g.z.queue.Pending()[0].ID
	if a == b {
		t.Fatal("new host collided IDs")
	}
	g.reject(zoneInput{Op: "act", ID: a, Answer: "not available"})
	g.reject(zoneInput{Op: "act", ID: b, Answer: "wrong zone"})
	g.panel("POST", "/ws04/stop", "", 200)
	g.panel("POST", "/ws02/start", "", 200)
	g.restart()
	g.send(zoneInput{Op: "act", ID: a, Answer: "only A"}, "completed")
	g.reject(zoneInput{Op: "act", ID: b, Answer: "still wrong"})
}

func TestHostBackupConflictingViews(t *testing.T) {
	f := collectionStart(t, false)
	tree, e := f.z.hostFiles(true)
	if e != nil {
		t.Fatal(e)
	}
	var m hostManifest
	if e = json.Unmarshal(tree[wxbridge.HostIndexFile], &m); e != nil {
		t.Fatal(e)
	}
	// Recomputing the outer file digests must not allow an inconsistent
	// task grant to override the state reconstructed from the transcript.
	key := "var/lib/workspace-compute/ws01/policy.json"
	tree[key] = []byte(`{"server":["task"],"set":[]}`)
	m.Hashes[key] = digestFile(tree[key])
	tree[wxbridge.HostIndexFile] = nativeJSON(m)
	if _, e = checkHostFiles(tree); e != nil {
		t.Fatal(e)
	}
	if z, e := readHostSnapshot(t.Context(), tree); e == nil {
		z.close()
		t.Fatal("conflicting projections")
	}
}

func TestHostFilesNativeWithoutMetadata(t *testing.T) {
	original := collectionStart(t, false)
	files, e := original.z.hostFiles(false)
	if e != nil {
		t.Fatal(e)
	}
	for k := range files {
		if strings.HasPrefix(k, "study/") {
			delete(files, k)
		}
	}
	files[hostControl("ws02")+"mode.json"] = []byte(`{"mode":"manual","seq":55}`)
	g, e := readHostSnapshot(t.Context(), files)
	if e != nil {
		t.Fatal(e)
	}
	defer g.close()
	if g.wechat.Mode() != "auto" || g.wechat.SavedMode().HaveSequence || g.modeStatus("ws02")["pending"] != true {
		t.Fatal("import consumed mode before poll")
	}
	if g.pollControlMode("") != "applied" || g.wechat.Mode() != "manual" || g.wechat.SavedMode().Sequence != 55 {
		t.Fatal("mode not applied")
	}
	if sel, e := g.manager.SelectStation("ws01", 0); e == nil && sel.Ready() {
		t.Fatal("assumed a station was online")
	}
	state, _ := g.manager.NativeState()
	var obj map[string]json.RawMessage
	if json.Unmarshal(state, &obj) != nil || obj["workspaces"] == nil {
		t.Fatal("state lost")
	}
	if len(g.manager.List()) != 2 || g.manager.Authorize("ws02", "ws01") != nil {
		t.Fatal(workspace.ErrDenied)
	}
}

func TestHostTurnProjectionVersions(t *testing.T) {
	f := collectionStart(t, false)
	msg := f.send(assistMessage("origin", "检查迁移"), "forward")
	f.send(assistCommand(msg["id"].(string), ""), "assistant")
	legacy, err := f.z.projectHostFormat(true, true, false)
	if err != nil {
		t.Fatal(err)
	}
	current, err := f.z.hostFiles(true)
	if err != nil {
		t.Fatal(err)
	}
	var name string
	for key := range current {
		if strings.HasSuffix(key, "/turns.json") {
			name = key
			break
		}
	}
	if name == "" || legacy[name] != nil || bytes.Equal(legacy[wxbridge.HostIndexFile], current[wxbridge.HostIndexFile]) {
		t.Fatal("expected distinct complete projections")
	}
	for _, tree := range []wxbridge.BridgeTree{legacy, current} {
		g, err := readHostSnapshot(t.Context(), tree)
		if err != nil {
			t.Fatal(err)
		}
		again, err := g.hostFiles(true)
		g.close()
		if err != nil || !maps.EqualFunc(again, current, bytes.Equal) {
			t.Fatal("backup did not reconstruct the original activity", err)
		}
	}
	// Both internally consistent formats must be rejected if the
	// activity flag is swapped independently of the actual files.
	for _, tree := range []wxbridge.BridgeTree{legacy, current} {
		index, err := checkHostFiles(tree)
		if err != nil {
			t.Fatal(err)
		}
		mixed := maps.Clone(tree)
		index.Turns = !index.Turns
		mixed[wxbridge.HostIndexFile] = nativeJSON(index)
		if g, err := readHostSnapshot(t.Context(), mixed); err == nil {
			g.close()
			t.Fatal("mixed generations")
		}
	}
}
