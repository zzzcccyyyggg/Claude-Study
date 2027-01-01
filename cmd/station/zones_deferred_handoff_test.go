package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"path"
	"slices"
	"testing"

	"wscompute/station"
	"wscompute/wxbridge"
)

// Keep the default station on slot 1. Waiting follows the submitted job
// to slot 2, but subsequent file operations must name its actual station.
type deferredReceipt struct {
	wait            row
	sent            row
	id, job, source string
	size            int64
}

func deferredFlow(t *testing.T) *collectionFlow {
	t.Helper()
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	nativeConnection(f, `{"outAuto":false}`, "")
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	return f
}

func deferredZIP(f *collectionFlow, agent, name, body string) deferredReceipt {
	f.t.Helper()
	sent := assistantFolderTurn(f, agent, name, body)
	id := sent["id"].(string)
	run := pcObservation(sent, "--站", "2", "run", "ZIP打包", nativeInput+name, "--bg")
	job := f.send(run, "submitted")["job"].(string)
	source := "成果/packed-" + job + ".zip"
	f.reject(pcObservation(sent, "--站", "2", "get", source, pcOutDir))
	wait := pcObservation(sent, "wait", job)
	wait.PC.DeferGet = true
	out := f.send(wait, "completed")
	trace, _ := out["requests"].([]string)
	if out["id"] != id || out["job"] != job || out["task"] != "ZIP打包" || out["slot"] != 2 ||
		out["state"] != "done" || out["path"] != source || out["result"] != source ||
		len(trace) == 0 || slices.ContainsFunc(trace, func(op string) bool { return op != "wait" }) {
		f.t.Fatal("wait fetched data or lost the station path", out)
	}
	v := f.z.turns[id]
	if v.deferred == nil || v.deferred.Path != source || v.deferred.Bytes <= 0 || v.job != nil || v.output != nil || v.canCompute || v.stationAnswer != "" || len(f.z.offers) != 0 {
		f.t.Fatal("wait must retain only the completed output descriptor")
	}
	state := collectStatus(f, sent)
	if state["pending_get"] != source || state["slot"] != 2 || state["task"] != "ZIP打包" ||
		state["has_result"] != false || state["can_compute"] != false {
		f.t.Fatal("wrong status while waiting for a download", state)
	}
	rec := f.z.history.Events[len(f.z.history.Events)-1]
	if rec.Request.Op != "wait" || rec.Request.Mode != "defer-get" || rec.Request.ID != job || rec.Outcome == nil ||
		rec.Outcome.Job.File != nil || rec.Outcome.Job.Deferred == nil || *rec.Outcome.Job.Deferred != *v.deferred {
		f.t.Fatal("wait did not record a separate descriptor")
	}
	f.reject(wait)
	f.reject(run)
	f.reject(zoneInput{Op: "assistant", ID: id, Assistant: &assistantInput{UseResult: true}})
	if _, err := f.z.nativeSnapshot(); err == nil {
		f.t.Fatal("ordinary directory accepted undownloaded station output")
	}
	return deferredReceipt{wait: out, sent: sent, id: id, job: job, source: source, size: v.deferred.Bytes}
}

func (d deferredReceipt) get(dest string) zoneInput {
	return pcObservation(d.sent, "--站", "2", "get", d.source, pcOutDir+dest)
}

func (d deferredReceipt) download(f *collectionFlow, dest string) []byte {
	f.t.Helper()
	q := d.get(dest)
	out := f.send(q, "pc-get")
	name := dest
	if name == "" {
		name = path.Base(d.source)
	}
	rec := f.z.history.Events[len(f.z.history.Events)-1]
	if rec.Request.Op != "pc-get" || rec.Request.Mode != "defer-get" || rec.Request.ID != d.id ||
		!slices.Equal(rec.Request.Params, []string{d.source, name}) || rec.Outcome == nil || rec.Outcome.Job.File == nil {
		f.t.Fatal("missing recorded download")
	}
	data := rec.Outcome.Job.File.Data
	trace, _ := out["requests"].([]string)
	want := []string{"get"}
	if d.size > station.InlineBytes {
		want = append(want, "xfer.pc", "want", "sum")
	}
	if out["job"] != d.job || out["id"] != d.id || out["slot"] != 2 || out["exit_code"] != 0 || out["path"] != d.source ||
		out["name"] != name || out["size"] != len(data) || int64(len(data)) != d.size || out["sha256"] != digestFile(data) || !slices.Equal(trace, want) {
		f.t.Fatal("wrong explicit download", out)
	}
	v := f.z.turns[d.id]
	if v.deferred != nil || v.output == nil || v.output.Name != name || v.stationAnswer != fmt.Sprintf("ZIP打包已完成，生成 %d 字节的文件。", d.size) || out["result"] != v.stationAnswer {
		f.t.Fatal("file did not replace the deferred descriptor")
	}
	if state := collectStatus(f, d.sent); state["has_result"] != true || state["pending_get"] != nil || state["can_compute"] != false {
		f.t.Fatal("wrong status after explicit download", state)
	}
	f.reject(q)
	f.reject(d.get("重复领取.zip"))
	return data
}

func TestDeferredHandoffMigration(t *testing.T) {
	for _, tc := range []struct{ label, dest string }{{"original", ""}, {"renamed", "交付件.zip"}} {
		t.Run(tc.label, func(t *testing.T) {
			f := deferredFlow(t)
			const body = "合成资料，只交给原私聊。"
			d := deferredZIP(f, "claude", "样本.txt", body)
			entry := assistantFolderLS(f, d.sent, 2, "成果", true, 1)[0]
			if entry.Name != path.Base(d.source) || entry.Size != d.size || entry.Dir {
				t.Fatal("station did not list its completed result", entry)
			}
			name := tc.dest
			if name == "" {
				name = path.Base(d.source)
			}
			data := d.download(f, tc.dest)
			checkPackedResult(t, data, []byte(body))
			f.restart()
			f.reject(d.get(tc.dest))
			if len(f.z.slots) != 0 {
				t.Fatal("replay reopened a station")
			}
			tree := turnsSnapshot(f)
			if !bytes.Equal(tree[nativeOutputRoot+name], data) {
				t.Fatal("missing downloaded bytes")
			}
			if name != path.Base(d.source) && tree[nativeOutputRoot+path.Base(d.source)] != nil {
				t.Fatal("exported both the original and renamed output")
			}
			saved := handoffGuardCopy(t, tree).link.Result
			wantSource := ""
			if tc.dest != "" {
				wantSource = path.Base(d.source)
			}
			if saved.Source != wantSource || len(saved.Files) != 1 || saved.Files[0].Name != name {
				t.Fatal("wrong saved source or delivery name", saved)
			}
			g, err := handoffGuardImport(t, tree)
			if err != nil {
				t.Fatal(err)
			}
			fresh := importedHandoff(g)
			g.reject(pcObservation(fresh, "--站", "2", "get", d.source, pcOutDir))
			id := fresh["id"].(string)
			if g.z.turns[id].stationSource != wantSource {
				t.Fatal("lost source name on import")
			}
			finishGet(g, id)
			note := g.send(zoneInput{Op: "dispatch-peek"}, "outbox")
			offer, ok := note["file"].(wxbridge.FileDecision)
			if !ok || offer.Name != name || offer.Status != "offered" || note["to"] != "主控" || note["request"] != id {
				t.Fatal("wrong offer after migration", note)
			}
			g.send(zoneInput{Op: "ack", ID: note["id"].(string)}, "ack")
			g.restart()
			other := dispatchMsg("wrong-owner", "/取 "+name)
			other.Message.Title = "乙方"
			if out := g.send(other, "reply"); out["attachment"] != nil {
				t.Fatal("another private chat received the result")
			}
			claim := g.send(dispatchMsg("claim", "/取 "+name), "reply")
			file, ok := claim["attachment"].(*labFile)
			if !ok || file.Name != name || !bytes.Equal(file.Data, data) || len(g.z.slots) != 0 || len(g.z.offers) != 0 {
				t.Fatal("wrong claim after restart")
			}
			if out := g.send(dispatchMsg("again", "/取 "+name), "reply"); out["attachment"] != nil {
				t.Fatal("claimed a one-use result twice")
			}
		})
	}
}

func TestDeferredHandoffColdBeforeDownload(t *testing.T) {
	f := deferredFlow(t)
	d := deferredZIP(f, "claude", "样本.txt", "冷重启")
	f.restart()
	v := f.z.turns[d.id]
	if v == nil || v.deferred == nil || v.deferred.Path != d.source || v.deferred.Bytes != d.size || v.output != nil || v.canCompute {
		t.Fatal("replay lost or promoted the undownloaded descriptor")
	}
	if state := collectStatus(f, d.sent); state["pending_get"] != d.source || state["has_result"] != false {
		t.Fatal("replay presented a download as complete", state)
	}
	f.reject(d.get(""))
	f.reject(pcObservation(d.sent, "wait", d.job))
	f.reject(pcObservation(d.sent, "run", "自检"))
	if _, err := f.z.nativeSnapshot(); err == nil || len(f.z.slots) != 0 || len(f.z.offers) != 0 {
		t.Fatal("a descriptor became an attachment or restarted the worker")
	}
}

// Renaming grants a local delivery name, not a second station filename.
// The ordinary directory must still describe a single fixed-task output.
func TestDeferredHandoffRenameGuard(t *testing.T) {
	f := deferredFlow(t)
	d := deferredZIP(f, "claude", "样本.txt", "仅改名一次")
	const name = "交付.zip"
	d.download(f, name)
	tree := turnsSnapshot(f)
	turn := f.z.turns[d.id]
	for _, tc := range []struct {
		name string
		edit func(*handoffGuardEdit, *nativeResult)
	}{
		{"missing-source", func(e *handoffGuardEdit, r *nativeResult) { r.Source = "" }},
		{"source-is-path", func(e *handoffGuardEdit, r *nativeResult) { r.Source = d.source }},
		{"source-is-delivery-name", func(e *handoffGuardEdit, r *nativeResult) { r.Source = name }},
		{"wrong-extension", func(e *handoffGuardEdit, r *nativeResult) {
			r.Files[0].Name = "交付.txt"
			e.tree[nativeOutputRoot+"交付.txt"] = e.tree[nativeOutputRoot+name]
			delete(e.tree, nativeOutputRoot+name)
		}},
		{"failed-but-renamed", func(e *handoffGuardEdit, r *nativeResult) {
			r.Answer, r.Files = "文件未能发布到当前会话。", nil
			delete(e.tree, nativeOutputRoot+name)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := handoffGuardCopy(t, tree)
			r := e.link.Result
			if r.Source != path.Base(d.source) || len(r.Files) != 1 || r.Files[0].Name != name || f.z.resultBinding(turn, e.item, e.link) != r.Binding {
				t.Fatal("wrong reference for a renamed output")
			}
			tc.edit(e, r)
			r.Binding = f.z.resultBinding(turn, e.item, e.link)
			if _, err := handoffGuardImport(t, e.reseal()); err == nil {
				t.Fatal("imported inconsistent source and delivery names")
			}
		})
	}
}

func TestDeferredHandoffAuthorization(t *testing.T) {
	f := deferredFlow(t)
	a := deferredZIP(f, "claude", "样本.txt", "甲")
	b := deferredZIP(f, "codex", "另一份.txt", "乙")
	n := len(f.z.history.Events)
	wrong := a.get("")
	wrong.PC.Handle = b.sent["handle"].(string)
	f.reject(wrong)
	f.reject(pcObservation(a.sent, "get", a.source, pcOutDir))
	f.reject(pcObservation(a.sent, "--站", "1", "get", a.source, pcOutDir))
	for _, args := range [][]string{
		{"get", a.source}, {"get", b.source, pcOutDir}, {"get", a.source, b.source, pcOutDir},
		{"get", a.source, pcOutDir + "错误.txt"}, {"get", a.source, nativeInput + "改名.zip"},
		{"get", a.source, pcOutDir + "../错位.zip"}, {"get", a.source, pcOutDir + "子目录/错位.zip"},
	} {
		f.reject(pcObservation(a.sent, append([]string{"--站", "2"}, args...)...))
	}
	f.reject(pcObservation(b.sent, "--站", "2", "get", a.source, pcOutDir))
	f.reject(zoneInput{Op: "pc-get", Mode: "defer-get", Slot: 2, ID: a.id, Params: []string{a.source, path.Base(a.source)}})
	if len(f.z.history.Events) != n {
		t.Fatal("rejected operations changed the transcript")
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(a.get(""))
	f.send(zoneInput{Op: "file-link"}, "file-link")
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":[]}`, 200)
	f.reject(a.get(""))
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
	checkPackedResult(t, a.download(f, ""), []byte("甲"))
}

func TestDeferredHandoffOnlyFileWait(t *testing.T) {
	f := deferredFlow(t)
	sent := assistantFolderTurn(f, "claude", "样本.txt", "常规校验")
	run := pcObservation(sent, "run", "文件校验", nativeInput+"样本.txt", "--bg")
	run.PC.DeferGet = true
	f.reject(run)
	run.PC.DeferGet = false
	job := f.send(run, "submitted")["job"].(string)
	n := len(f.z.history.Events)
	f.reject(zoneInput{Op: "wait", ID: job, Mode: "defer-get"})
	for _, op := range []string{"cancel", "wait"} {
		q := pcObservation(sent, op, job)
		q.PC.DeferGet = true
		f.reject(q)
	}
	if len(f.z.history.Events) != n {
		t.Fatal("invalid mode changed the checksum receipt")
	}
	f.send(pcObservation(sent, "wait", job), "completed")
	if state := collectStatus(f, sent); state["has_result"] != true || state["pending_get"] != nil {
		t.Fatal("ordinary checksum wait was affected", state)
	}
}

func TestDeferredHandoffLarge(t *testing.T) {
	f := deferredFlow(t)
	raw := make([]byte, 520<<10)
	rng := rand.New(rand.NewPCG(51, 77))
	for i := range raw {
		raw[i] = 'a' + byte(rng.Uint32N(26))
	}
	d := deferredZIP(f, "codex", "样本.txt", string(raw))
	if d.size <= station.InlineBytes {
		t.Fatal("fixture did not exercise block transfer")
	}
	checkPackedResult(t, d.download(f, "大件.zip"), raw)
	rec := f.z.history.Events[len(f.z.history.Events)-1]
	if !rec.validOutcome() {
		t.Fatal("missing block download receipt")
	}
	invalid := *rec.Outcome
	rec.Outcome = &invalid
	invalid.Job.Trace = nil
	if rec.validOutcome() {
		t.Fatal("accepted a large file without a transfer trace")
	}
	f.restart()
	if len(f.z.slots) != 0 || f.z.turns[d.id].output == nil {
		t.Fatal("lost downloaded blocks on replay")
	}
}

func TestDeferredHandoffHistory(t *testing.T) {
	f := deferredFlow(t)
	d := deferredZIP(f, "claude", "样本.txt", "历史文件")
	waitIndex := len(f.z.history.Events) - 1
	result := f.send(d.get("记录.zip"), "pc-get")
	getIndex := len(f.z.history.Events) - 1
	raw, err := json.Marshal(f.z.history)
	if err != nil {
		t.Fatal(err)
	}
	// A valid copy must replay before checking inconsistent yet correctly
	// checksummed copies of the two separate events.
	f.restart()
	for _, tc := range []struct {
		name string
		edit func(wait, get *zoneRecord)
	}{
		{"legacy-wait", func(w, g *zoneRecord) { w.Revision = 16 }},
		{"legacy-get", func(w, g *zoneRecord) { g.Revision = 16 }},
		{"wait-mode", func(w, g *zoneRecord) { w.Request.Mode = "" }},
		{"wait-path", func(w, g *zoneRecord) { w.Outcome.Job.Deferred.Path = "成果/packed-other.zip" }},
		{"wait-size", func(w, g *zoneRecord) { w.Outcome.Job.Deferred.Bytes++ }},
		{"wait-file", func(w, g *zoneRecord) { w.Outcome.Job.File = g.Outcome.Job.File }},
		{"wait-trace", func(w, g *zoneRecord) { w.Outcome.Job.Trace = append(w.Outcome.Job.Trace, "get") }},
		{"wait-missing", func(w, g *zoneRecord) { w.Outcome.Job.Deferred = nil }},
		{"get-mode", func(w, g *zoneRecord) { g.Request.Mode = "" }},
		{"get-source", func(w, g *zoneRecord) { g.Request.Params[0] = "成果/packed-other.zip" }},
		{"get-destination", func(w, g *zoneRecord) { g.Request.Params[1] = "其他.zip" }},
		{"get-job", func(w, g *zoneRecord) { g.Outcome.Job.ID = "other" }},
		{"get-name", func(w, g *zoneRecord) { g.Outcome.Job.File.Name = "other.zip" }},
		{"get-byte", func(w, g *zoneRecord) { g.Outcome.Job.File.Data[0] ^= 1 }},
		{"get-trace", func(w, g *zoneRecord) { g.Outcome.Job.Trace = []string{"wait", "get"} }},
		{"get-disguised-as-wait", func(w, g *zoneRecord) {
			g.Outcome.Job.Trace = []string{"wait"}
			copied := maps.Clone(result)
			copied["requests"] = g.Outcome.Job.Trace
			g.Result = rowHash(copied)
		}},
		{"get-deferred", func(w, g *zoneRecord) { g.Outcome.Job.Deferred = w.Outcome.Job.Deferred }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var h zoneHistory
			if err := json.Unmarshal(raw, &h); err != nil {
				t.Fatal(err)
			}
			tc.edit(&h.Events[waitIndex], &h.Events[getIndex])
			cp, err := h.checkpoint()
			if err != nil {
				t.Fatal(err)
			}
			if z, err := restoreZones(t.Context(), cp["snapshot"].([]byte)); err == nil {
				z.close()
				t.Fatal("accepted inconsistent deferred handoff")
			}
		})
	}
}
