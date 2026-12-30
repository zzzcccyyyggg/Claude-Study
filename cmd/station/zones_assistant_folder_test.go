package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"path"
	"slices"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/wxbridge"
)

func assistantFolderTurn(f *collectionFlow, agent, name, text string) row {
	f.t.Helper()
	f.send(inboundMsg("doc-"+agent, name, text, 0), "buffer")
	f.send(dispatchMsg("caption-"+agent, "@"+agent+" 打包"), "buffer")
	b := f.inFlush(4)
	if len(b) != 1 || b[0]["uploaded"] != 1 {
		f.t.Fatal("expected a single input", b)
	}
	return f.send(assistCommand(b[0]["id"].(string), ""), "assistant")
}

func assistantFolderOutput(f *collectionFlow, sent row, slot int, op string, args ...string) string {
	f.t.Helper()
	argv := []string{op}
	if slot != 1 {
		argv = []string{"--站", fmt.Sprint(slot), op}
	}
	n, stations := len(f.z.history.Events), len(f.z.slots)
	got := f.send(pcObservation(sent, append(argv, args...)...), "pc-"+op)
	text, ok := got["stdout"].(string)
	if !ok || text == "" || strings.HasSuffix(text, "\n") || got["exit_code"] != 0 || got["work"] != f.z.work || got["slot"] != slot {
		f.t.Fatalf("unexpected %s output %v", op, got)
	}
	if len(f.z.history.Events) != n || len(f.z.slots) != stations {
		f.t.Fatal("lookup started a station or wrote history")
	}
	return text
}

func assistantFolderLS(f *collectionFlow, sent row, slot int, name string, dir bool, count int) []station.Entry {
	f.t.Helper()
	args := []string{"--json"}
	if name != "" {
		args = append(args, "--", name)
	}
	out := assistantFolderOutput(f, sent, slot, "ls", args...)
	var got station.LsReply
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Path != name || got.Dir != dir || got.Truncated || len(got.Entries) != count || got.Entries == nil {
		f.t.Fatal("unexpected listing", name, out, err)
	}
	for _, e := range got.Entries {
		if e.Other || e.Name == "" || e.MTime.IsZero() {
			f.t.Fatal("invalid entry", e)
		}
	}
	return got.Entries
}

func assistantFolderDU(f *collectionFlow, sent row, name string, files, dirs, size int64) {
	f.t.Helper()
	out := assistantFolderOutput(f, sent, 1, "du", name, "--json", "--json")
	want := station.DuReply{Path: name, Files: files, Dirs: dirs, Bytes: size}
	var got station.DuReply
	if err := json.Unmarshal([]byte(out), &got); err != nil || got != want {
		f.t.Fatal("expected", want, "got", out, err)
	}
}

func assistantFolderBatch(f *collectionFlow, sent row) string {
	f.t.Helper()
	batch := assistantFolderLS(f, sent, 1, "素材", true, 1)[0]
	if !batch.Dir || !strings.HasPrefix(batch.Name, "批次-") {
		f.t.Fatal(batch)
	}
	return "素材/" + batch.Name
}

func TestAssistantFolderListingAndReceipt(t *testing.T) {
	f := collectionStart(t, false)
	const name = "说明甲.txt"
	sent := assistantFolderTurn(f, "codex", name, "hello")
	assistantFolderLS(f, sent, 1, "", true, 0)
	assistantFolderDU(f, sent, "", 0, 0, 0)
	if s := assistantFolderOutput(f, sent, 1, "ls", "."); s != "（空文件夹）" {
		t.Fatal(s)
	}
	if s := assistantFolderOutput(f, sent, 1, "du", "/"); s != "算力站文件夹：0 个文件，0 个文件夹，共 0 B（0 字节）" {
		t.Fatal(s)
	}
	job := f.send(pcObservation(sent, "run", "ZIP打包", nativeInput+name, "--bg"), "submitted")["job"].(string)
	output := "packed-" + job + ".zip"
	root := assistantFolderLS(f, sent, 1, "", true, 1)
	if root[0].Name != "素材" || !root[0].Dir {
		t.Fatal(root)
	}
	batch := assistantFolderBatch(f, sent)
	file := batch + "/" + name
	listed := assistantFolderLS(f, sent, 1, batch, true, 1)[0]
	if listed.Name != name || listed.Dir || listed.Size != 5 {
		t.Fatal(listed)
	}
	if entry := assistantFolderLS(f, sent, 1, file, false, 1)[0]; entry != listed {
		t.Fatal(entry, listed)
	}
	var actual station.LsReply
	if err := f.z.slots[1].call(&labTask{}, "ls", station.PathReq{Path: file}, &actual); err != nil || len(actual.Entries) != 1 || actual.Entries[0] != listed {
		t.Fatal("listing does not match the live station", actual, err)
	}
	if s := assistantFolderOutput(f, sent, 1, "ls", "././//"+file); !strings.HasSuffix(s, "5 B  "+name) {
		t.Fatal(s)
	}
	if s := assistantFolderOutput(f, sent, 1, "du", "--", "///"+batch); s != "「"+batch+"」：1 个文件，0 个文件夹，共 5 B（5 字节）" {
		t.Fatal(s)
	}
	assistantFolderDU(f, sent, file, 1, 0, 5)
	assistantFolderDU(f, sent, "素材", 1, 1, 5)
	assistantFolderDU(f, sent, "", 1, 2, 5)
	// Station completion can race the listing. The result must remain
	// invisible until the owner successfully collects the task receipt.
	f.reject(pcObservation(sent, "ls", "成果/"+output))
	wait := pcObservation(sent, "wait", job)
	f.send(wait, "completed")
	f.reject(wait)
	result := assistantFolderLS(f, sent, 1, "成果", true, 1)[0]
	if result.Name != output || result.Size <= 0 || result.Dir {
		t.Fatal(result)
	}
	if got := assistantFolderLS(f, sent, 1, "成果/"+output, false, 1)[0]; got != result {
		t.Fatal(got)
	}
	assistantFolderDU(f, sent, "成果", 1, 0, result.Size)
	assistantFolderDU(f, sent, "", 2, 3, result.Size+5)
	f.send(zoneInput{Op: "assistant", ID: wait.ID, Assistant: &assistantInput{UseResult: true}}, "assistant")
	f.reject(pcObservation(sent, "ls"))
}

func TestAssistantFolderTurnIsolation(t *testing.T) {
	f := collectionStart(t, false)
	a := assistantFolderTurn(f, "codex", "甲.txt", "first")
	b := assistantFolderTurn(f, "claude", "乙.txt", "second")
	if a["thread"] == b["thread"] {
		t.Fatal("expected two assistant threads")
	}
	run := func(sent row, name string) string {
		t.Helper()
		job := f.send(pcObservation(sent, "run", "ZIP打包", nativeInput+name, "--bg"), "submitted")["job"].(string)
		f.send(pcObservation(sent, "wait", job), "completed")
		return "成果/packed-" + job + ".zip"
	}
	ra := run(a, "甲.txt")
	rb := run(b, "乙.txt")
	ba, bb := assistantFolderBatch(f, a), assistantFolderBatch(f, b)
	if ba == bb || ra == rb {
		t.Fatal("shared receipt or batch")
	}
	for _, tc := range []struct {
		sent                                         row
		batch, name, result, otherBatch, otherResult string
	}{
		{a, ba, "甲.txt", ra, bb, rb}, {b, bb, "乙.txt", rb, ba, ra},
	} {
		one := assistantFolderLS(f, tc.sent, 1, tc.batch, true, 1)[0]
		res := assistantFolderLS(f, tc.sent, 1, "成果", true, 1)[0]
		if one.Name != tc.name || res.Name != path.Base(tc.result) {
			t.Fatal(one, res)
		}
		assistantFolderDU(f, tc.sent, "", 2, 3, one.Size+res.Size)
		for _, op := range []string{"ls", "du"} {
			f.reject(pcObservation(tc.sent, op, tc.otherBatch))
			f.reject(pcObservation(tc.sent, op, tc.otherResult))
		}
	}
}

func TestAssistantFolderUnboundSibling(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantFolderTurn(f, "codex", "已授权.txt", "bound")
	f.send(pcObservation(sent, "run", "文件校验", nativeInput+"已授权.txt"), "completed")
	batch := assistantFolderBatch(f, sent)
	// A file written independently to this worker was never an input to the
	// authenticated turn, even though it shares the physical directory.
	other := batch + "/未绑定.txt"
	data := []byte("unrelated")
	q := proto.PutReq{Path: other, Size: int64(len(data)), Sha256: digestFile(data), Data: data}
	var put proto.PutReply
	if err := f.z.slots[1].call(&labTask{}, "put", q, &put); err != nil || !put.Done {
		t.Fatal("could not prepare sibling", err)
	}
	if got := assistantFolderLS(f, sent, 1, batch, true, 1)[0]; got.Name != "已授权.txt" {
		t.Fatal(got)
	}
	assistantFolderDU(f, sent, batch, 1, 0, 5)
	f.reject(pcObservation(sent, "ls", other))
	f.reject(pcObservation(sent, "du", other))
}

func TestAssistantFolderAuthorizationAndColdStart(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantFolderTurn(f, "codex", "样本.txt", "hello")
	f.send(pcObservation(sent, "run", "ZIP打包", nativeInput+"样本.txt"), "completed")
	batch := assistantFolderBatch(f, sent)
	f.reject(pcObservation(sent, "--站", "2", "ls"))
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	assistantFolderLS(f, sent, 2, "", true, 0)
	f.reject(pcObservation(sent, "--站", "2", "du", batch))
	f.reject(pcObservation(sent, "--站", "3", "ls"))
	deny := func() {
		t.Helper()
		f.reject(pcObservation(sent, "ls"))
		f.reject(pcObservation(sent, "du", batch))
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	deny()
	f.send(zoneInput{Op: "file-link"}, "file-link")
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":[]}`, 200)
	deny()
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	deny()
	f.send(zoneInput{Op: "link"}, "linked")
	assistantFolderLS(f, sent, 1, batch, true, 1)
	f.restart()
	assistantFolderLS(f, sent, 1, "", true, 0)
	assistantFolderDU(f, sent, "", 0, 0, 0)
	f.reject(pcObservation(sent, "ls", batch))
	if len(f.z.slots) != 0 {
		t.Fatal("cold read restarted a worker")
	}
	// The next worker can reuse the slot and batch sequence. A saved
	// receipt must not regain access to the replacement's live storage.
	next := assistantFolderTurn(f, "claude", "新样本.txt", "replacement")
	f.send(pcObservation(next, "run", "ZIP打包", nativeInput+"新样本.txt"), "completed")
	otherBatch := assistantFolderBatch(f, next)
	assistantFolderLS(f, sent, 1, "", true, 0)
	assistantFolderDU(f, sent, "", 0, 0, 0)
	f.reject(pcObservation(sent, "ls", otherBatch))
}

func TestAssistantFolderInvalidRequests(t *testing.T) {
	f := collectionStart(t, false)
	f.send(collectionMsg("invalid"), "forward")
	sent := tickSent(f)
	n := len(f.z.history.Events)
	for _, op := range []string{"ls", "du"} {
		for _, args := range [][]string{
			{"one", "two"}, {"--all"}, {"--", "--json"}, {"--json", "--bad"}, {"../outside"}, {"/etc/hosts"}, {"素材/../成果"},
			{"素材\\批次-1"}, {"素材/批次-1/未知.txt"}, {nativeInput + "样本.txt"}, {"成果//a.txt"}, {"a\x00b"},
		} {
			f.reject(pcObservation(sent, append([]string{op}, args...)...))
		}
		q := pcObservation(sent, op)
		q.PC.Handle = "term_unrelated"
		f.reject(q)
		f.reject(zoneInput{Op: "pc-" + op})
	}
	if len(f.z.slots) != 0 || len(f.z.history.Events) != n {
		t.Fatal("invalid input had side effects")
	}
	assistantFolderLS(f, sent, 1, "", true, 0)
}

func TestAssistantFolderWorkspaceRestart(t *testing.T) {
	p := newTestSupervisor(t, false)
	supervisedStep(t, p, inboundMsg("doc", "文件.txt", "abc", 0), "buffer")
	supervisedStep(t, p, dispatchMsg("caption", "@codex 打包"), "buffer")
	flush := supervisedStep(t, p, zoneInput{Op: "advance", Seconds: 4}, "flushed")
	id := flush["items"].([]any)[0].(map[string]any)["id"].(string)
	sent := supervisedStep(t, p, assistCommand(id, ""), "assistant")
	job := supervisedStep(t, p, pcObservation(sent, "run", "ZIP打包", nativeInput+"文件.txt", "--bg"), "submitted")["job"].(string)
	read := func(name string) string {
		t.Helper()
		before := p.committed
		got := supervisedStep(t, p, pcObservation(sent, "ls", "--json", name), "pc-ls")
		if p.committed != before || len(p.stations) != 1 {
			t.Fatal("lookup changed persistent state")
		}
		return got["stdout"].(string)
	}
	batch := read("素材")
	if !strings.Contains(batch, "批次-") {
		t.Fatal(batch)
	}
	supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
	if after := read("素材"); after != batch {
		t.Fatal("changed batch", after, batch)
	}
	supervisedStep(t, p, pcObservation(sent, "wait", job), "completed")
	result := read("成果")
	if !strings.Contains(result, "packed-"+job+".zip") {
		t.Fatal(result)
	}
	supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
	if after := read("成果"); after != result {
		t.Fatal("changed result", after, result)
	}
}

func assistantFolderUnpack(f *collectionFlow, agent, body string) (row, string, string) {
	f.t.Helper()
	var buf bytes.Buffer
	archive := zip.NewWriter(&buf)
	for _, name := range []string{"子目录/汇总.txt", "另一份.txt"} {
		w, err := archive.Create(name)
		if err != nil {
			f.t.Fatal(err)
		}
		if _, err = w.Write([]byte(body)); err != nil {
			f.t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		f.t.Fatal(err)
	}
	input := agent + ".zip"
	sent := assistantFolderTurn(f, agent, input, buf.String())
	job := f.send(pcObservation(sent, "run", "ZIP解包", nativeInput+input, "--bg"), "submitted")["job"].(string)
	f.send(pcObservation(sent, "wait", job), "completed")
	return sent, job, "成果/unpacked-" + job
}

func TestAssistantFolderGetAndClaim(t *testing.T) {
	for _, tc := range []struct{ mode, dest, want string }{
		{"default", "", "汇总.txt"},
		{"directory", "data/transfer/out/", "汇总.txt"},
		{"rename", "data/transfer/out/答复.txt", "答复.txt"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f := collectionStart(t, false)
			nativeConnection(f, `{"outAuto":false}`, "")
			const body = "小计 37"
			sent, job, dir := assistantFolderUnpack(f, "codex", body)
			file := dir + "/子目录/汇总.txt"
			assistantFolderLS(f, sent, 1, dir, true, 2)
			assistantFolderDU(f, sent, dir, 2, 1, 2*int64(len(body)))
			entry := assistantFolderLS(f, sent, 1, file, false, 1)[0]
			if entry.Name != "汇总.txt" || entry.Size != int64(len(body)) {
				t.Fatal(entry)
			}
			args := []string{"get", file}
			if tc.dest != "" {
				args = append(args, tc.dest)
			}
			get := pcObservation(sent, args...)
			r := f.send(get, "pc-get")
			stdout, _ := r["stdout"].(string)
			req, _ := r["requests"].([]string)
			if r["id"] != sent["id"] || r["job"] != job || r["name"] != tc.want || r["work"] != "ws01" || r["slot"] != 1 || r["exit_code"] != 0 ||
				(r["size"] != len(body) && r["size"] != int64(len(body))) || stdout == "" || strings.HasSuffix(stdout, "\n") || !slices.Contains(req, "get") {
				t.Fatal("wrong extraction receipt", r)
			}
			f.reject(get)
			// Another source cannot replace this selection, even with -f.
			f.reject(pcObservation(sent, "get", "-f", dir+"/另一份.txt", pcOutDir+tc.want))
			f.restart()
			if len(f.z.slots) != 0 {
				t.Fatal("recreated the original station")
			}
			f.reject(get)
			f.send(zoneInput{Op: "assistant", ID: get.ID, Assistant: &assistantInput{UseResult: true}}, "assistant")
			f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
			note := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
			offer, ok := note["file"].(wxbridge.FileDecision)
			if !ok || offer.Status != "offered" || offer.Name != tc.want || note["to"] != "主控" {
				t.Fatal("missing offer after cold restart", note)
			}
			f.send(zoneInput{Op: "ack", ID: note["id"].(string)}, "ack")
			claim := f.send(dispatchMsg("claim", "/取 "+tc.want), "reply")
			attachment, ok := claim["attachment"].(*labFile)
			if !ok || attachment.Name != tc.want || string(attachment.Data) != body {
				t.Fatal(claim)
			}
		})
	}
}

func TestAssistantFolderGetAuthorization(t *testing.T) {
	f := collectionStart(t, false)
	a, _, dirA := assistantFolderUnpack(f, "codex", "内容甲")
	b, _, dirB := assistantFolderUnpack(f, "claude", "内容乙")
	const relative = "/子目录/汇总.txt"
	file := dirA + relative
	n := len(f.z.history.Events)
	f.reject(zoneInput{Op: "pc-get", ID: a["id"].(string), Params: []string{file, "汇总.txt"}})
	for _, args := range [][]string{
		{"get"}, {"get", dirA}, {"get", dirB + relative}, {"get", dirA + "/子目录/../另一份.txt"},
		{"get", file, "data/transfer/out/改名.csv"}, {"get", file, "data/transfer/in/汇总.txt"},
		{"get", file, "data/transfer/out/../汇总.txt"}, {"get", file, "data/transfer/out/a/汇总.txt"},
		{"get", file, "data/transfer/out/汇总.txt", "more"},
	} {
		f.reject(pcObservation(a, args...))
	}
	f.reject(pcObservation(b, "get", file))
	wrong := pcObservation(a, "get", file)
	wrong.PC.Handle = b["handle"].(string)
	f.reject(wrong)
	if len(f.z.history.Events) != n {
		t.Fatal("rejected get affected history")
	}
	get := pcObservation(a, "get", file)
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	f.reject(pcObservation(a, "--站", "2", "get", file))
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(get)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":[]}`, 200)
	f.reject(get)
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
	f.send(get, "pc-get")
	f.reject(get)
}

func TestAssistantFolderGetLargeMember(t *testing.T) {
	f := collectionStart(t, false)
	rng := rand.New(rand.NewPCG(43, 2))
	raw := make([]byte, station.InlineBytes+1937)
	for i := range raw {
		raw[i] = 'a' + byte(rng.Uint32N(26))
	}
	sent, job, dir := assistantFolderUnpack(f, "codex", string(raw))
	file := dir + "/子目录/汇总.txt"
	out := f.send(pcObservation(sent, "get", file), "pc-get")
	trace, _ := out["requests"].([]string)
	if out["job"] != job || out["size"] != len(raw) || out["path"] != file || out["sha256"] != digestFile(raw) ||
		!slices.Contains(trace, "xfer.pc") || !slices.Contains(trace, "sum") {
		t.Fatal("expected a verified block transfer", out)
	}
	h := f.z.history
	got := h.Events[len(h.Events)-1].Outcome.Job.File
	if got == nil || !bytes.Equal(got.Data, raw) {
		t.Fatal("wrong large member data")
	}
	f.restart()
	if len(f.z.slots) != 0 {
		t.Fatal("replay restarted the worker")
	}
	f.reject(pcObservation(sent, "get", file))
}

func TestAssistantFolderGetOutboundPolicy(t *testing.T) {
	for name, data := range map[string]string{
		"empty":     "",
		"binary":    "\x00\x01\x02\x00",
		"sensitive": "password=not-a-real-secret",
	} {
		t.Run(name, func(t *testing.T) {
			f := collectionStart(t, false)
			sent, _, dir := assistantFolderUnpack(f, "codex", data)
			file := dir + "/子目录/汇总.txt"
			n := len(f.z.history.Events)
			f.reject(pcObservation(sent, "get", file))
			f.reject(pcObservation(sent, "get", file, "data/transfer/out/重命名.txt"))
			if len(f.z.history.Events) != n || f.z.turns[sent["id"].(string)].output != nil || len(f.z.offers) != 0 {
				t.Fatal("rejected output mutated the turn")
			}
		})
	}
}

func TestAssistantFolderGetRejectInconsistentHistory(t *testing.T) {
	f := collectionStart(t, false)
	sent, _, dir := assistantFolderUnpack(f, "codex", "plain")
	file := dir + "/子目录/汇总.txt"
	out := f.send(pcObservation(sent, "get", file, "data/transfer/out/结果.txt"), "pc-get")
	h := f.z.history
	last := &h.Events[len(h.Events)-1]
	if last.Request.Op != "pc-get" || last.Outcome == nil || last.Outcome.Job.File == nil {
		t.Fatal("missing recorded file")
	}
	original, err := json.Marshal(last)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*zoneRecord){
		"path":        func(r *zoneRecord) { r.Request.Params[0] = dir + "/其他/汇总.txt" },
		"destination": func(r *zoneRecord) { r.Request.Params[1] = "结果.csv" },
		"job":         func(r *zoneRecord) { r.Outcome.Job.ID = "other" },
		"member":      func(r *zoneRecord) { r.Outcome.Job.File.Name = "其他.txt" },
		"data":        func(r *zoneRecord) { r.Outcome.Job.File.Data = []byte("other") },
		"trace":       func(r *zoneRecord) { r.Outcome.Job.Trace = []string{"get", "get"} },
		"failed":      func(r *zoneRecord) { r.Outcome.Failed = true },
		"legacy":      func(r *zoneRecord) { r.Revision = 8 },
	} {
		t.Run(name, func(t *testing.T) {
			var rec zoneRecord
			if err := json.Unmarshal(original, &rec); err != nil {
				t.Fatal(err)
			}
			change(&rec)
			*last = rec
			// The outer checksum is valid; authorization and the saved result
			// must still agree on the exact task, source, destination and bytes.
			cp, err := h.checkpoint()
			if err != nil {
				t.Fatal(err)
			}
			if z, err := restoreZones(t.Context(), cp["snapshot"].([]byte)); err == nil {
				z.close()
				t.Fatal("accepted an inconsistent file receipt")
			}
		})
	}
	if out["path"] != file || out["sha256"] != digestFile([]byte("plain")) {
		t.Fatal("missing source path or digest", out)
	}
}
