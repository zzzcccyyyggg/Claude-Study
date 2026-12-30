package main

import (
	"archive/zip"
	"bytes"
	"slices"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/station"
)

// The VM fixture recognizes a single literal. The archive only travels
// through the synthetic file, job and reply APIs.
func scriptTurnArchive(f *collectionFlow, agent, label string, batch bool) (row, string, string) {
	f.t.Helper()
	var data bytes.Buffer
	w := zip.NewWriter(&data)
	add := func(name, body string) {
		f.t.Helper()
		entry, err := w.Create(name)
		if err != nil {
			f.t.Fatal(err)
		}
		if _, err := entry.Write([]byte(body)); err != nil {
			f.t.Fatal(err)
		}
	}
	add("alpha/main.py", "print(\""+label+"\")\n")
	if batch {
		add("beta/main.js", "console.log(\"批次的第二项\");\n")
		add("gamma/note.py", "只是普通文字。\n")
	}
	if err := w.Close(); err != nil {
		f.t.Fatal(err)
	}
	name := agent + ".zip"
	sent := assistantFolderTurn(f, agent, name, data.String())
	note := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if note["request"] != sent["id"] || note["kind"] != "ack" {
		f.t.Fatal(note)
	}
	f.send(zoneInput{Op: "ack", ID: note["id"].(string)}, "ack")
	dest := "素材/示例/" + name
	put := assistantVMCommand(f, sent, 2, "pc-put", "put", nativeInput+name, "素材/示例/")
	if !slices.Equal(put["paths"].([]string), []string{dest}) {
		f.t.Fatal(put)
	}
	unpack := f.send(pcObservation(sent, "--站", "2", "run", "ZIP解包", dest), "completed")
	id, ok := unpack["job"].(string)
	if !ok || id == "" || unpack["task"] != "ZIP解包" || unpack["slot"] != 2 {
		f.t.Fatal(unpack)
	}
	root := "成果/unpacked-" + id + "/"
	ls := assistantVMCommand(f, sent, 2, "pc-ls", "ls", "--json", root+"alpha")
	if !strings.Contains(ls["stdout"].(string), "main.py") {
		f.t.Fatal(ls)
	}
	return sent, id, root
}

func scriptTurnJobs(f *collectionFlow, sent row, parent string, ids ...string) {
	f.t.Helper()
	r := f.send(pcObservation(sent, "--站", "2", "jobs"), "jobs")
	jobs, ok := r["jobs"].([]proto.ActiveJob)
	if !ok || len(jobs) != 1+len(ids) || r["slot"] != 2 {
		f.t.Fatal(r)
	}
	expected := map[string]string{parent: "ZIP解包"}
	for _, id := range ids {
		expected[id] = "受控程序"
	}
	for _, job := range jobs {
		if expected[job.ID] != job.Task || job.Task == "" {
			f.t.Fatal("duplicate or foreign job", r)
		}
		delete(expected, job.ID)
	}
	if len(expected) > 0 {
		f.t.Fatal("missing", expected)
	}
}

func scriptTurnReply(f *collectionFlow, sent row, result string) {
	f.t.Helper()
	id := sent["id"].(string)
	done := f.send(zoneInput{Op: "assistant", ID: id, Assistant: &assistantInput{UseResult: true}}, "assistant")
	if done["next"] != "completed" || done["handle"] != sent["handle"] {
		f.t.Fatal(done)
	}
	f.inFlush(3)
	reply := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	agent := strings.TrimPrefix(sent["thread"].(string), "ext-")
	if reply["request"] != id || reply["to"] != "主控" || reply["file"] != nil || reply["attachment"] != nil ||
		!slices.Equal(reply["parts"].([]string), []string{"[" + agent + "] " + result}) {
		f.t.Fatal(reply)
	}
	ack := zoneInput{Op: "ack", ID: reply["id"].(string)}
	f.send(ack, "ack")
	f.reject(ack)
	f.reject(pcObservation(sent, "jobs"))
}

func TestPCScriptAssistantSeparateReceipts(t *testing.T) {
	f := vmRouteFlow(t, true)
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	tiers := func(enable bool) {
		t.Helper()
		raw := "{\"tiers\":[\"task\"]}"
		if enable {
			raw = "{\"tiers\":[\"task\",\"script\"]}"
		}
		if v := policyAdmin(f, "set", "ws01", raw); v["ok"] != true {
			t.Fatal(v)
		}
	}
	tiers(false)
	a, one, x := scriptTurnArchive(f, "codex", "独立回合", false)
	b, two, y := scriptTurnArchive(f, "claude", "批次的第一项", true)
	if one == two || a["id"] == b["id"] || a["handle"] == b["handle"] {
		t.Fatal(a, b)
	}
	single := pcObservation(a, "--站", "2", "script", "--bg", x+"alpha/main.py")
	paths := []string{y + "alpha/main.py", y + "beta/main.js", y + "gamma/note.py"}
	batch := pcObservation(b, "--站", "2", "script", "--并行", "2", "--bg", paths[0], ":::", paths[1], ":::", paths[2])
	f.reject(single)
	f.reject(batch)
	tiers(true)
	swapped := pcObservation(a, "--站", "2", "script", x+"alpha/main.py")
	swapped.PC.Handle = b["handle"].(string)
	f.reject(swapped)
	f.reject(pcObservation(a, "script", x+"alpha/main.py"))
	f.reject(pcObservation(a, "--站", "2", "script", paths[0]))
	f.reject(pcObservation(b, "--站", "2", "script", "--并行", "2", paths[0], x+"alpha/main.py"))
	f.reject(pcObservation(b, "--站", "2", "ls", x+"alpha"))
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(batch)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	scriptTurnJobs(f, a, one)
	scriptTurnJobs(f, b, two)
	s := f.send(single, "submitted")
	p := f.send(batch, "submitted")
	for _, v := range []row{s, p} {
		if v["fixture"] != true || v["slot"] != 2 || v["result"] != nil || !slices.Equal(v["requests"].([]string), []string{"script"}) {
			t.Fatal(v)
		}
	}
	id := s["job"].(string)
	jobs := p["jobs"].([]row)
	if p["remaining"] != 3 || len(jobs) != 3 || s["remaining"] != 1 {
		t.Fatal(s, p)
	}
	var ids []string
	for i, job := range jobs {
		key := job["job"].(string)
		if key == id || key == "" || slices.Contains(ids, key) || job["source"] != paths[i] {
			t.Fatal(job)
		}
		ids = append(ids, key)
		f.reject(pcObservation(a, "wait", key))
		f.reject(pcObservation(a, "cancel", key))
	}
	f.reject(single)
	f.reject(batch)
	f.reject(pcObservation(b, "wait", id))
	f.reject(pcObservation(b, "cancel", id))
	f.reject(zoneInput{Op: "wait", ID: ids[0]})
	scriptTurnJobs(f, a, one, id)
	scriptTurnJobs(f, b, two, ids...)
	wait := pcObservation(b, "--站", "2", "wait", ids[2])
	cancel := pcObservation(a, "--站", "2", "cancel", id)
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(wait)
	f.reject(cancel)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	c := f.send(cancel, "cancel")
	if c["remaining"] != 1 || c["result"] != nil || c["job"] != id || !slices.Equal(c["requests"].([]string), []string{"cancel"}) {
		t.Fatal(c)
	}
	f.reject(zoneInput{Op: "assistant", ID: a["id"].(string), Assistant: &assistantInput{UseResult: true}})
	failed := f.send(wait, "failed")
	if failed["exit_code"] != 1 || failed["remaining"] != 2 || failed["result"] != nil || failed["state"] != "done" ||
		!strings.Contains(failed["stdout"].(string), station.LiteralUnsupported) {
		t.Fatal(failed)
	}
	f.reject(wait)
	f.reject(zoneInput{Op: "assistant", ID: b["id"].(string), Assistant: &assistantInput{UseResult: true}})
	middle := f.send(pcObservation(b, "wait", ids[1]), "completed")
	if middle["remaining"] != 1 || middle["result"] != nil || !strings.Contains(middle["stdout"].(string), "批次的第二项") {
		t.Fatal(middle)
	}
	last := f.send(pcObservation(b, "wait", ids[0]), "completed")
	answer := last["result"].(string)
	if last["remaining"] != 0 || !strings.Contains(answer, "批次的第一项") || !strings.Contains(answer, "批次的第二项") ||
		!strings.Contains(answer, station.LiteralUnsupported) || strings.Contains(answer, "独立回合") {
		t.Fatal(last)
	}
	prev := -1
	for i, key := range ids {
		pos := strings.Index(answer, "「"+paths[i]+"」 → "+key)
		if pos <= prev {
			t.Fatal("out-of-order answer", answer)
		}
		prev = pos
	}
	w := pcObservation(a, "--站", "2", "wait", id)
	// Tier removal can cancel work that is still queued. Confirm the
	// batch first, then revoke access while the single receipt is pending.
	tiers(false)
	f.reject(w)
	f.reject(cancel)
	f.reject(pcObservation(b, "--站", "2", "jobs"))
	f.reject(zoneInput{Op: "assistant", ID: b["id"].(string), Assistant: &assistantInput{UseResult: true}})
	tiers(true)
	r, err := f.z.event(t.Context(), w)
	if err != nil || r["job"] != id || r["remaining"] != 0 || r["source"] != x+"alpha/main.py" {
		t.Fatal(r, err)
	}
	other := r["result"].(string)
	// The literal may already have finished by the time cancel is observed.
	if !((r["action"] == "completed" && r["state"] == "done" && strings.Contains(other, "独立回合")) ||
		(r["action"] == "cancelled" && r["state"] == "cancelled" && strings.Contains(other, "已取消"))) ||
		strings.Contains(other, "批次的") {
		t.Fatal(r)
	}
	f.reject(w)
	f.reject(cancel)
	scriptTurnJobs(f, a, one, id)
	scriptTurnJobs(f, b, two, ids...)
	scriptTurnReply(f, b, answer)
	scriptTurnReply(f, a, other)
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestPCScriptAssistantWithheldSummary(t *testing.T) {
	f := vmRouteFlow(t, true)
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	if policy := policyAdmin(f, "set", "ws01", `{"tiers":["task","script"]}`); policy["ok"] != true {
		t.Fatal(policy)
	}
	// This fixed phrase exercises the text filter without any real credentials.
	const marker = "口令=合成示例文本"
	sent, parent, root := scriptTurnArchive(f, "codex", marker, false)
	q := pcObservation(sent, "--站", "2", "script", root+"alpha/main.py")
	r := f.send(q, "failed")
	jobs, ok := r["jobs"].([]row)
	if !ok || len(jobs) != 1 || r["exit_code"] != 1 || r["remaining"] != 0 || jobs[0]["withheld"] != true || jobs[0]["stdout"] != nil || jobs[0]["exit_code"] != 1 {
		t.Fatal(r)
	}
	for _, field := range []string{"result", "stdout"} {
		line, ok := r[field].(string)
		if !ok || !strings.Contains(line, "输出已被文件检查拦截") || strings.Contains(line, "合成示例文本") {
			t.Fatal(r)
		}
	}
	scriptTurnJobs(f, sent, parent, r["job"].(string))
	f.reject(q)
	scriptTurnReply(f, sent, r["result"].(string))
}
