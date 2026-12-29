package main

import (
	"bytes"
	"context"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"wscompute/wxbridge"
)

func nativeStoreFlow(t *testing.T, dir string) *collectionFlow {
	t.Helper()
	store, e := wxbridge.OpenTransferStore(dir, false)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	z, e := loadStored(context.WithValue(t.Context(), stationProcesses{}, true), store, false)
	if e != nil {
		t.Fatal(e)
	}
	z.store = store
	t.Cleanup(z.close)
	return &collectionFlow{t, z}
}

func nativeFresh(t *testing.T, tree wxbridge.BridgeTree) string {
	t.Helper()
	base := t.TempDir()
	src, dst := filepath.Join(base, "原版格式"), filepath.Join(base, "新目录")
	if e := tree.WriteNew(src); e != nil {
		t.Fatal(e)
	}
	var reply bytes.Buffer
	if e := transferBridge(t.Context(), "bridge-import", src, dst, &reply); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(reply.String(), "主控") || strings.Contains(reply.String(), "正文") {
		t.Fatal("reported private content")
	}
	if err := os.Rename(src, src+"-detached"); err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestNativeSentWithTask(t *testing.T) {
	f := collectionStart(t, false)
	f.send(inboundMsg("one", "材料.txt", "only this private chat", 0), "buffer")
	f.send(assistMessage("caption", "请核对正文"), "buffer")
	items := f.inFlush(4)
	if len(items) != 1 {
		t.Fatal(items)
	}
	id := items[0]["id"].(string)
	first := f.send(assistCommand(id, ""), "assistant")
	f.send(assistMessage("other", "第二条"), "forward")
	f.send(inflightGroupInput(), "forward")
	tree, e := f.z.nativeSnapshot()
	if e != nil {
		t.Fatal(e)
	}
	dst := nativeFresh(t, tree)
	next := nativeStoreFlow(t, dst)
	if !next.z.now.Equal(f.z.now) || next.z.assistantHost != nil || len(next.z.slots) != 0 {
		t.Fatal("clock or eager execution")
	}
	heads := next.z.queue.Pending()
	if len(heads) != 3 {
		t.Fatal(len(heads))
	}
	id = heads[0].ID
	next.reject(assistCommand(heads[1].ID, "不能插队"))
	ready := next.send(assistCommand("", ""), "assistant")["items"].([]row)
	if len(ready) != 1 || ready[0]["id"] != heads[2].ID {
		t.Fatal(ready)
	}
	digest := digestFile([]byte("only this private chat"))
	out := next.send(zoneInput{Op: "compute", ID: id, Task: "文件校验", Params: []string{digest}}, "completed")
	if !strings.Contains(out["result"].(string), digest) {
		t.Fatal(out)
	}
	use := zoneInput{Op: "assistant", ID: id, Assistant: &assistantInput{UseResult: true}}
	next.reject(zoneInput{Op: "assistant", ID: heads[2].ID, Assistant: &assistantInput{UseResult: true}})
	done := next.send(use, "assistant")
	if done["handle"] != first["handle"] || !slices.Equal(done["steps"].([]string), []string{"wait", "after"}) {
		t.Fatal(done)
	}
	h := next.z.assistantHost.stats
	if h.Sends != 1 || h.Recovered != 1 {
		t.Fatal(h)
	}
	if e = next.z.save(next.z.store, ""); e != nil {
		t.Fatal(e)
	}
	next.z.close()
	if e = next.z.store.Close(); e != nil {
		t.Fatal(e)
	}
	again := nativeStoreFlow(t, dst)
	again.reject(use)
	if len(again.z.slots) > 0 || again.z.assistantHost != nil {
		t.Fatal("replay ran work")
	}
}

func TestNativeUncertainAndMode(t *testing.T) {
	tree := wxbridge.BridgeTree{
		nativeControl:                   []byte(`{"contacts":[{"name":"主控","agent":"claude"}]}`),
		nativeRoot + "modeseq.json":     []byte(`{"seq":11}`),
		nativeRoot + "pause":            {},
		nativeRoot + "route.json":       []byte(`{"current":"codex","default":"claude"}`),
		nativeRoot + "bubbles.json":     []byte(`[{"side":"L","text":"旧消息"}]`),
		nativeRoot + "queue/codex.json": []byte(`[{"id":"51ad7849cc11","at":1700000000,"text":"核对正文","state":"sending"}]`),
	}
	dir := nativeFresh(t, tree)
	f := nativeStoreFlow(t, dir)
	f.reject(zoneInput{Op: "mode", Sequence: 11, Mode: "auto"})
	if f.z.wechat.Mode() != "manual" || len(f.z.queue.Pending()) != 0 || f.z.assistantHost != nil {
		t.Fatal("lost pause or resubmitted uncertain entry")
	}
	f.send(zoneInput{Op: "mode", Sequence: 12, Mode: "auto"}, "mode")
	notice := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if notice["to"] != "主控" || !strings.Contains(notice["parts"].([]string)[0], "没有重发") {
		t.Fatal(notice)
	}
	if f.z.wechat.ChatState()[0].Agent != "codex" {
		t.Fatal("selection lost")
	}
	f.confirm(notice)
	if e := f.z.save(f.z.store, ""); e != nil {
		t.Fatal(e)
	}
	f.z.close()
	f.z.store.Close()
	g := nativeStoreFlow(t, dir)
	g.reject(zoneInput{Op: "dispatch-peek"})
	if g.z.wechat.Mode() != "auto" || len(g.z.queue.Pending()) > 0 {
		t.Fatal("warning duplicated on restart")
	}
}

func TestNativeMixedQueueIDs(t *testing.T) {
	f := collectionStart(t, false)
	f.send(assistMessage("old", "先发"), "forward")
	f.send(assistMessage("new", "后发"), "forward")
	pair := f.z.queue.Pending()
	if len(pair) != 2 {
		t.Fatal(len(pair))
	}
	f.z.turns[pair[0].ID].nativeID = pair[1].ID
	tree, e := f.z.nativeSnapshot()
	if e != nil {
		t.Fatal(e)
	}
	next := nativeStoreFlow(t, nativeFresh(t, tree))
	reloaded := next.z.queue.Pending()
	if len(reloaded) != 2 || next.z.turns[reloaded[0].ID].nativeID != pair[1].ID || next.z.turns[reloaded[1].ID].nativeID == pair[1].ID || reloaded[0].Text != pair[0].Text || reloaded[1].Text != pair[1].Text {
		t.Fatal("queue IDs or ordering lost")
	}
}

func TestNativeAnswerDoesNotClaimNextRequest(t *testing.T) {
	tree := wxbridge.BridgeTree{
		nativeControl:                    []byte(`{"contacts":[{"name":"主控","agent":"claude"}]}`),
		nativeRoot + "queue/claude.json": []byte(`[{"id":"new","at":1700000000,"text":"新问题","state":"queued"}]`),
		nativeRoot + "sendq.json":        []byte(`[{"id":"old","text":"上一个答复","to":"主控","kind":"answer","target":"claude"}]`),
	}
	f := nativeStoreFlow(t, nativeFresh(t, tree))
	result := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if result["request"] != "" || len(f.z.queue.Pending()) != 1 {
		t.Fatal("answer bound to next request")
	}
}

func TestNativeRejectGroupInputLink(t *testing.T) {
	f := collectionStart(t, false)
	f.send(inboundMsg("private", "note.txt", "private only", 0), "buffer")
	f.send(inflightGroupInput(), "forward")
	tree, e := f.z.nativeSnapshot()
	if e != nil {
		t.Fatal(e)
	}
	meta, e := readNativeIndex(tree)
	if e != nil {
		t.Fatal(e)
	}
	r := f.z.queue.Pending()[0]
	turn := f.z.turns[r.ID]
	meta.Tasks = make(map[string]nativeLinks)
	for _, p := range f.z.wechat.PeerSlots() {
		if p.Name == turn.peer && p.Group {
			meta.Tasks[r.ID] = nativeLinks{Slot: p.Slot, Thread: turn.thread, Names: []string{"note.txt"}}
		}
	}
	if len(meta.Tasks) != 1 {
		t.Fatal("missing group fixture")
	}
	tree["snapshot.json"] = nativeJSON(meta)
	z, e := newZones()
	if e != nil {
		t.Fatal(e)
	}
	defer z.close()
	z.now = meta.At
	if z.loadBridgeSeed(&bridgeSeed{Files: tree}) == nil {
		t.Fatal("private input exposed to group")
	}
}

func TestNativeTransferRefusals(t *testing.T) {
	f := collectionStart(t, false)
	f.send(inboundMsg("blob", "a.txt", "hello", 0), "buffer")
	tree, e := f.z.nativeSnapshot()
	if e != nil {
		t.Fatal(e)
	}
	for name, change := range map[string]func(wxbridge.BridgeTree){
		"removed": func(d wxbridge.BridgeTree) { delete(d, nativeInput+"a.txt") },
		"changed": func(d wxbridge.BridgeTree) { d[nativeInput+"a.txt"] = []byte("new") },
		"dup": func(d wxbridge.BridgeTree) {
			delete(d, "snapshot.json")
			d[nativeRoot+"route.json"] = []byte(`{"current":"codex","current":"claude"}`)
		},
		"case-alias": func(d wxbridge.BridgeTree) {
			delete(d, "snapshot.json")
			d[nativeRoot+"config.json"] = []byte(`{"quote":"inline","QUOTE":"drop"}`)
		},
		"sensitive": func(d wxbridge.BridgeTree) {
			delete(d, "snapshot.json")
			d[nativeRoot+"bubbles.json"] = []byte(`[{"side":"L","text":"password=not-a-real-password"}]`)
		},
		"bad-slot": func(d wxbridge.BridgeTree) {
			delete(d, "snapshot.json")
			d[nativeRoot+"peers/7/queue/codex.json"] = []byte("[]")
		},
		"bad-layout": func(d wxbridge.BridgeTree) { delete(d, "snapshot.json"); d[nativeRoot+"layout.json"] = []byte("{}") },
	} {
		t.Run(name, func(t *testing.T) {
			cp := maps.Clone(tree)
			change(cp)
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dest")
			if e := cp.WriteNew(src); e != nil {
				t.Fatal(e)
			}
			if transferBridge(t.Context(), "bridge-import", src, dst, io.Discard) == nil {
				t.Fatal("invalid input created store")
			}
			if _, e := os.Stat(dst); !os.IsNotExist(e) {
				t.Fatal("target modified")
			}
		})
	}
}
