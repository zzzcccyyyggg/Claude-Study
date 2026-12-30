package main

import (
	"maps"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

// A real queue head, two selected members in non-directory order, and a
// second private slot. No output has been presented to either contact.
func handoffGuardTree(t *testing.T) wxbridge.BridgeTree {
	t.Helper()
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	nativeConnection(f, `{"outAuto":false}`, "")
	sent, paths := multiGetSource(f, "claude", []string{"z.txt", "内层/a.txt"}, []string{"甲件", "乙件"})
	r := f.send(multiGetInput(sent, paths...), "pc-get")
	if r["exit_code"] != 0 || len(f.z.offers) != 0 {
		t.Fatal("expected an unpresented batch", r)
	}
	tree := turnsSnapshot(f)
	if string(tree[nativeOutputRoot+"z.txt"]) != "甲件" || string(tree[nativeOutputRoot+"a.txt"]) != "乙件" {
		t.Fatal("missing station bytes")
	}
	result := handoffGuardCopy(t, tree).link.Result
	if len(result.Files) != 2 || result.Files[0].Name != "z.txt" || result.Files[1].Name != "a.txt" ||
		result.Task != "ZIP解包" || result.Slot != 1 || !result.Batch {
		t.Fatal("unexpected result manifest", result)
	}
	return tree
}

// Match the ordinary bridge-import path up to, but excluding, writing the
// destination. Each import gets a new identity even for identical bytes.
func handoffGuardImport(t *testing.T, tree wxbridge.BridgeTree) (*collectionFlow, error) {
	t.Helper()
	meta, err := readNativeIndex(tree)
	if err != nil {
		return nil, err
	}
	f := collectionStart(t, false)
	f.z.now = meta.At.UTC()
	seed := &bridgeSeed{Files: tree, ImportID: freshImportID()}
	f.z.history = &zoneHistory{Version: 1, SeedRevision: zoneRevision, Epoch: f.z.now, Bridge: seed, used: len(nativeJSON(seed)) + 16}
	if err := f.z.loadBridgeSeed(seed); err != nil {
		return nil, err
	}
	return f, nil
}

const handoffGuardQueue = nativeRoot + "queue/claude.json"

type handoffGuardEdit struct {
	tree  wxbridge.BridgeTree
	index *nativeIndex
	item  nativeRequest
	link  nativeLinks
}

func handoffGuardCopy(t *testing.T, src wxbridge.BridgeTree) *handoffGuardEdit {
	t.Helper()
	meta, err := readNativeIndex(src)
	if err != nil || len(meta.Tasks) != 1 {
		t.Fatal("expected exactly one indexed result", err)
	}
	items, err := nativeList[nativeRequest](src[handoffGuardQueue], 1)
	if err != nil || len(items) != 1 || items[0].State != "sent" {
		t.Fatal("unexpected queue head", items, err)
	}
	link := meta.Tasks[items[0].ID]
	if link.Result == nil || len(link.Result.Binding) != 64 {
		t.Fatal("missing result binding", link)
	}
	return &handoffGuardEdit{maps.Clone(src), meta, items[0], link}
}

func (e *handoffGuardEdit) reseal() wxbridge.BridgeTree {
	delete(e.tree, "snapshot.json")
	e.index.Hashes = map[string]string{}
	e.index.seal(e.tree)
	return e.tree
}

func TestNativeHandoffGuardManifest(t *testing.T) {
	tree := handoffGuardTree(t)
	if _, err := handoffGuardImport(t, handoffGuardCopy(t, tree).reseal()); err != nil {
		t.Fatal("unchanged index did not round trip", err)
	}
	damaged := maps.Clone(tree)
	damaged[nativeOutputRoot+"z.txt"] = []byte("替换")
	if _, err := handoffGuardImport(t, damaged); err == nil {
		t.Fatal("damaged copy accepted")
	}
	for _, tc := range []struct {
		name string
		edit func(*handoffGuardEdit)
	}{
		{"missing-owner", func(e *handoffGuardEdit) { delete(e.index.Tasks, e.item.ID) }},
		{"orphan-binding", func(e *handoffGuardEdit) { e.index.Tasks["orphan"] = e.link }},
		{"moved-to-another-contact", func(e *handoffGuardEdit) {
			e.tree[nativeRoot+"peers/2/queue/claude.json"] = e.tree[handoffGuardQueue]
			e.tree[handoffGuardQueue] = []byte("[]")
			e.tree[secondTurns] = e.tree[rootTurns]
			delete(e.tree, rootTurns)
			e.link.Slot, e.link.Thread = "2", "ext-claude-2"
			e.index.Tasks[e.item.ID] = e.link
		}},
		{"wrong-station", func(e *handoffGuardEdit) { e.link.Result.Slot = 2 }},
		{"missing-binding", func(e *handoffGuardEdit) { e.link.Result.Binding = "" }},
		{"wrong-binding", func(e *handoffGuardEdit) { e.link.Result.Binding = strings.Repeat("0", 64) }},
		{"missing-file", func(e *handoffGuardEdit) { delete(e.tree, nativeOutputRoot+"z.txt") }},
		{"extra-file", func(e *handoffGuardEdit) { e.tree[nativeOutputRoot+"other.txt"] = []byte("额外") }},
		{"changed-content", func(e *handoffGuardEdit) { e.tree[nativeOutputRoot+"z.txt"] = []byte("替换") }},
		{"changed-content-and-digest", func(e *handoffGuardEdit) {
			data := []byte("替换")
			e.tree[nativeOutputRoot+"z.txt"] = data
			e.link.Result.Files[0].SHA256 = digestFile(data)
		}},
		{"swapped-members", func(e *handoffGuardEdit) {
			files := e.link.Result.Files
			files[0], files[1] = files[1], files[0]
		}},
		{"premature-offer", func(e *handoffGuardEdit) {
			f := e.link.Result.Files[0]
			e.index.Outputs = []nativeOutput{{Name: f.Name, Owners: []string{"乙方"}, Once: true,
				State: "offered", SHA256: f.SHA256, ModifiedNS: f.MTimeNS}}
		}},
		{"already-sent", func(e *handoffGuardEdit) {
			e.tree[nativeRoot+"sent.json"] = nativeJSON(e.link.Result.Files[:1])
		}},
		{"sent-metadata-only", func(e *handoffGuardEdit) {
			f := e.link.Result.Files[0]
			e.tree[nativeRoot+"sent.json"] = nativeJSON([]row{{"name": f.Name, "size": f.Size, "mtime_ns": f.MTimeNS, "sha256": nil}})
		}},
		{"sent-folded-name", func(e *handoffGuardEdit) {
			f := e.link.Result.Files[0]
			f.Name = strings.ToUpper(f.Name)
			e.tree[nativeRoot+"sent.json"] = nativeJSON([]nativeResultFile{f})
		}},
		{"already-claimed", func(e *handoffGuardEdit) {
			f := e.link.Result.Files[1]
			e.tree[nativeRoot+"got.json"] = nativeJSON([]wxbridge.NativeGot{{Name: f.Name, SHA256: f.SHA256, T: e.index.At.Unix()}})
		}},
		{"claimed-folded-name", func(e *handoffGuardEdit) {
			f := e.link.Result.Files[1]
			e.tree[nativeRoot+"peers/2/got.json"] = nativeJSON([]wxbridge.NativeGot{{Name: strings.ToUpper(f.Name), SHA256: f.SHA256, T: e.index.At.Unix()}})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := handoffGuardCopy(t, tree)
			tc.edit(e)
			if _, err := handoffGuardImport(t, e.reseal()); err == nil {
				t.Fatal("inconsistent result accepted after refreshing directory checksums")
			}
		})
	}
}

func TestNativeHandoffGuardQueue(t *testing.T) {
	tree := handoffGuardTree(t)
	for _, tc := range []struct {
		name string
		edit func(*handoffGuardEdit, *nativeRequest)
	}{
		{"different-request", func(e *handoffGuardEdit, q *nativeRequest) {
			delete(e.index.Tasks, q.ID)
			q.ID = "other-request"
			e.index.Tasks[q.ID] = e.link
		}},
		{"different-text", func(e *handoffGuardEdit, q *nativeRequest) { q.Text = "换成另一条请求" }},
		{"group-sender", func(e *handoffGuardEdit, q *nativeRequest) { q.Sender = "张三" }},
		{"different-ack", func(e *handoffGuardEdit, q *nativeRequest) { q.Acked = !q.Acked }},
		{"back-to-queue", func(e *handoffGuardEdit, q *nativeRequest) {
			q.State, q.SentAt, q.Before = "queued", "", nil
			delete(e.tree, rootTurns)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := handoffGuardCopy(t, tree)
			tc.edit(e, &e.item)
			e.tree[handoffGuardQueue] = nativeJSON([]nativeRequest{e.item})
			if _, err := handoffGuardImport(t, e.reseal()); err == nil {
				t.Fatal("changed request accepted with an old station result")
			}
		})
	}
}

// Refresh both digests. Shape, ownership and file policy must hold even
// for a consistent index, independent of the copy-damage checks.
func TestNativeHandoffGuardStructure(t *testing.T) {
	tree := handoffGuardTree(t)
	g, err := handoffGuardImport(t, tree)
	if err != nil {
		t.Fatal(err)
	}
	pending := g.z.queue.Pending()
	if len(pending) != 1 || g.z.turns[pending[0].ID] == nil {
		t.Fatal("no unique imported queue head", pending)
	}
	turn := g.z.turns[pending[0].ID]
	for _, tc := range []struct {
		name string
		edit func(*handoffGuardEdit, *nativeResult)
	}{
		{"wrong-peer-slot", func(e *handoffGuardEdit, r *nativeResult) { e.link.Slot = "2" }},
		{"wrong-thread", func(e *handoffGuardEdit, r *nativeResult) { e.link.Thread = "ext-claude-2" }},
		{"second-compute", func(e *handoffGuardEdit, r *nativeResult) { e.link.CanCompute = true }},
		{"unknown-station", func(e *handoffGuardEdit, r *nativeResult) { r.Slot = 4 }},
		{"changed-task", func(e *handoffGuardEdit, r *nativeResult) { r.Task = "ZIP打包" }},
		{"changed-answer", func(e *handoffGuardEdit, r *nativeResult) { r.Answer = "另一份答复" }},
		{"too-few-members", func(e *handoffGuardEdit, r *nativeResult) { r.Answer = "解包完成，共 1 个文件，12 字节。" }},
		{"too-few-bytes", func(e *handoffGuardEdit, r *nativeResult) { r.Answer = "解包完成，共 2 个文件，11 字节。" }},
		{"file-summary-without-file", func(e *handoffGuardEdit, r *nativeResult) {
			for _, f := range r.Files {
				delete(e.tree, nativeOutputRoot+f.Name)
			}
			r.Task, r.Answer, r.Batch, r.Files = "ZIP打包", "ZIP打包已完成，生成 12 字节的文件。", false, nil
		}},
		{"text-batch-as-images", func(e *handoffGuardEdit, r *nativeResult) {
			r.Task, r.Answer = "图片转格式", "图片转格式共 2 张，完成 2 张，未完成 0 张。"
		}},
		{"text-as-archive", func(e *handoffGuardEdit, r *nativeResult) {
			delete(e.tree, nativeOutputRoot+r.Files[1].Name)
			r.Task, r.Answer, r.Batch, r.Files = "ZIP打包", "ZIP打包已完成，生成 6 字节的文件。", false, r.Files[:1]
		}},
		{"text-posing-as-image", func(e *handoffGuardEdit, r *nativeResult) {
			r.Files[1].Name = "a.png"
			e.tree[nativeOutputRoot+"a.png"] = e.tree[nativeOutputRoot+"a.txt"]
			delete(e.tree, nativeOutputRoot+"a.txt")
		}},
		{"wrong-size", func(e *handoffGuardEdit, r *nativeResult) { r.Files[0].Size = 0 }},
		{"wrong-digest", func(e *handoffGuardEdit, r *nativeResult) { r.Files[1].SHA256 = r.Files[0].SHA256 }},
		{"before-submission", func(e *handoffGuardEdit, r *nativeResult) {
			for i := range r.Files {
				r.Files[i].MTimeNS = turn.dispatch.sent.UnixNano() - 1
			}
		}},
		{"after-export", func(e *handoffGuardEdit, r *nativeResult) {
			for i := range r.Files {
				r.Files[i].MTimeNS = e.index.At.UnixNano() + 1
			}
		}},
		{"not-a-batch", func(e *handoffGuardEdit, r *nativeResult) { r.Batch = false }},
		{"duplicate-member", func(e *handoffGuardEdit, r *nativeResult) {
			r.Files[1] = r.Files[0]
			delete(e.tree, nativeOutputRoot+"a.txt")
		}},
		{"case-collision", func(e *handoffGuardEdit, r *nativeResult) {
			r.Files[1].Name = "Z.txt"
			e.tree[nativeOutputRoot+"Z.txt"] = e.tree[nativeOutputRoot+"a.txt"]
			delete(e.tree, nativeOutputRoot+"a.txt")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := handoffGuardCopy(t, tree)
			r := e.link.Result
			if g.z.resultBinding(turn, e.item, e.link) != r.Binding {
				t.Fatal("wrong reference turn")
			}
			tc.edit(e, r)
			r.Binding = g.z.resultBinding(turn, e.item, e.link)
			e.index.Tasks[e.item.ID] = e.link
			if _, err := handoffGuardImport(t, e.reseal()); err == nil {
				t.Fatal("invalid result accepted with refreshed bindings")
			}
		})
	}
}

func TestNativeHandoffGuardOwnership(t *testing.T) {
	tree := handoffGuardTree(t)
	importOnce := func() (*collectionFlow, row) {
		t.Helper()
		g, err := handoffGuardImport(t, tree)
		if err != nil {
			t.Fatal(err)
		}
		items := g.send(zoneInput{Op: "assistant-status", Mode: "collect"}, "assistant-status")["items"].([]row)
		if len(items) != 1 || items[0]["thread"] != "ext-claude" || items[0]["next"] != "wait" ||
			items[0]["can_compute"] != false || items[0]["has_result"] != true {
			t.Fatal("wrong imported terminal", items)
		}
		if origin, _ := items[0]["origin"].(string); origin == "" {
			t.Fatal("missing import identity", items)
		}
		ack := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
		if ack["kind"] != "ack" || ack["request"] != items[0]["id"] || ack["to"] != "主控" || ack["attachment"] != nil {
			t.Fatal("wrong assistant acknowledgement", ack)
		}
		g.send(zoneInput{Op: "ack", ID: ack["id"].(string)}, "ack")
		return g, items[0]
	}
	revoked, old := importOnce()
	revoked.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	revoked.reject(zoneInput{Op: "assistant", ID: old["id"].(string), Assistant: &assistantInput{UseResult: true}})
	confirmUnconfiguredClaim(revoked, "revoked", "/取 z.txt")
	g, current := importOnce()
	if old["origin"] == current["origin"] {
		t.Fatal("two imports must not share a collection identity")
	}
	use := observedTurn(current, "use_result", true)
	use["origin"] = current["origin"]
	g.restart()
	invalid := row{"origin": old["origin"], "thread": "ext-codex", "id": "other-request", "handle": "other-terminal"}
	for key, value := range invalid {
		wrong := maps.Clone(use)
		wrong[key] = value
		if got := tickCollected(g, 0, wrong); len(got) != 0 {
			t.Fatal("accepted a mismatched observation", key, got)
		}
	}
	g.reject(pcObservation(current, "run", "自检"))
	g.reject(zoneInput{Op: "compute", ID: current["id"].(string), Task: "自检"})
	out := g.send(dispatchMsg("early", "/取 z.txt"), "reply")
	if out["attachment"] != nil {
		t.Fatal("delivered an attachment before the assistant's reply", out)
	}
	confirmTextReply(g, out)
	if len(g.z.slots) != 0 || len(g.z.offers) != 0 {
		t.Fatal("the imported handoff reopened a station or offered an attachment early")
	}
	checkCollected(t, tickCollected(g, 1, use), current, "completed", "wait", "after")
	g.restart()
	if got := tickCollected(g, 1, use); len(got) != 0 || len(g.z.slots) != 0 {
		t.Fatal("result consumed twice or resubmitted", got)
	}
}

// A query produces both a table preview and a CSV. collectFixed selects
// the actual file, so a text-only rule would reject a legitimate export.
func TestNativeHandoffGuardQuery(t *testing.T) {
	f := collectionStart(t, false)
	const csv = "地区,销量\n成都,2\n北京,4\n"
	sent := assistantFolderTurn(f, "claude", "表.csv", csv)
	out := f.send(pcObservation(sent, "run", "表格查询", nativeInput+"表.csv", "SELECT * FROM 表"), "completed")
	name := "query-" + out["job"].(string) + ".csv"
	tree := turnsSnapshot(f)
	if string(tree[nativeOutputRoot+name]) != csv {
		t.Fatal("missing query CSV", name)
	}
	g, err := handoffGuardImport(t, tree)
	if err != nil {
		t.Fatal(err)
	}
	g.restart()
	items := g.send(zoneInput{Op: "assistant-status", Mode: "collect"}, "assistant-status")["items"].([]row)
	if len(items) != 1 || items[0]["has_result"] != true || items[0]["can_compute"] != false {
		t.Fatal("missing query result", items)
	}
	turn := g.z.turns[items[0]["id"].(string)]
	for _, wrong := range []string{"report-123.csv", "query-vm-123.csv"} {
		t.Run(wrong, func(t *testing.T) {
			e := handoffGuardCopy(t, tree)
			r := e.link.Result
			if len(r.Files) != 1 || r.Files[0].Name != name || g.z.resultBinding(turn, e.item, e.link) != r.Binding {
				t.Fatal("missing query binding")
			}
			e.tree[nativeOutputRoot+wrong] = e.tree[nativeOutputRoot+name]
			delete(e.tree, nativeOutputRoot+name)
			r.Files[0].Name = wrong
			r.Binding = g.z.resultBinding(turn, e.item, e.link)
			if _, err := handoffGuardImport(t, e.reseal()); err == nil {
				t.Fatal("unexpected query output name accepted", wrong)
			}
		})
	}
	finishGet(g, items[0]["id"].(string))
	reply := g.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	file, ok := reply["attachment"].(*labFile)
	if !ok || file.Name != name || string(file.Data) != csv || reply["to"] != "主控" || len(g.z.slots) != 0 {
		t.Fatal("query result changed on recovery", reply)
	}
}
