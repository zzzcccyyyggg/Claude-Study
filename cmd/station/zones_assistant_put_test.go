package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"wscompute/station"
	"wscompute/wxbridge"
)

func assistantPutTurn(f *collectionFlow, agent string, files ...labFile) row {
	f.t.Helper()
	for i, file := range files {
		f.send(inboundMsg(fmt.Sprintf("%s-doc-%d", agent, i), file.Name, string(file.Data), 0), "buffer")
	}
	f.send(dispatchMsg("caption-"+agent, "@"+agent+" 处理附件"), "buffer")
	items := f.inFlush(4)
	if len(items) != 1 || items[0]["uploaded"] != len(files) {
		f.t.Fatal(items)
	}
	return f.send(assistCommand(items[0]["id"].(string), ""), "assistant")
}

func assistantPut(f *collectionFlow, sent row, slot int, paths []string, sizes []int64, args ...string) row {
	f.t.Helper()
	argv := []string{"put"}
	if slot != 1 {
		argv = []string{"--站", fmt.Sprint(slot), "put"}
	}
	n := len(f.z.history.Events)
	got := f.send(pcObservation(sent, append(argv, args...)...), "pc-put")
	names, _ := got["paths"].([]string)
	counts, _ := got["sizes"].([]int64)
	trace, _ := got["requests"].([]string)
	out, _ := got["stdout"].(string)
	if got["work"] != f.z.work || got["slot"] != slot || got["id"] != sent["id"] || got["exit_code"] != 0 ||
		!slices.Equal(names, paths) || !slices.Equal(counts, sizes) || len(trace) == 0 || trace[0] != "put" ||
		out == "" || strings.HasSuffix(out, "\n") || n != len(f.z.history.Events) {
		f.t.Fatal("unexpected upload receipt or persistent change", got)
	}
	return got
}

func assistantPutClaim(f *collectionFlow, sent row, job string, want ...labFile) {
	f.t.Helper()
	f.send(zoneInput{Op: "assistant", ID: sent["id"].(string), Assistant: &assistantInput{UseResult: true}}, "assistant")
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	note := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	offer, ok := note["file"].(wxbridge.FileDecision)
	if !ok || note["to"] != "主控" || note["request"] != sent["id"] || offer.Name != "packed-"+job+".zip" || offer.Status != "offered" {
		f.t.Fatal("wrong result offer", note)
	}
	f.send(zoneInput{Op: "ack", ID: note["id"].(string)}, "ack")
	claim := f.send(dispatchMsg("claim", "/取 "+offer.Name), "reply")
	attachment, ok := claim["attachment"].(*labFile)
	if !ok || attachment.Name != offer.Name || len(attachment.Data) != offer.Size {
		f.t.Fatal("wrong archive", claim)
	}
	z, err := zip.NewReader(bytes.NewReader(attachment.Data), int64(len(attachment.Data)))
	if err != nil || len(z.File) != len(want) {
		f.t.Fatal("wrong ZIP", err)
	}
	for i, member := range z.File {
		fd, err := member.Open()
		if err != nil {
			f.t.Fatal(err)
		}
		data, err := io.ReadAll(fd)
		if e := fd.Close(); e != nil || err != nil || member.Name != want[i].Name || !bytes.Equal(data, want[i].Data) {
			f.t.Fatal("wrong member order, name or bytes", member.Name, err, e)
		}
	}
}

func TestAssistantPutReorderedZIP(t *testing.T) {
	f := collectionStart(t, false)
	a := labFile{Name: "a.txt", Data: []byte("one")}
	b := labFile{Name: "b.txt", Data: []byte("second")}
	c := labFile{Name: "c.txt", Data: []byte("not selected")}
	sent := assistantPutTurn(f, "codex", a, b, c)
	base := "素材/资料/"
	x, y := base+a.Name, base+b.Name
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	got := assistantPut(f, sent, 2, []string{x, y}, []int64{3, 6}, nativeInput+a.Name, nativeInput+b.Name, base)
	if !slices.Equal(got["requests"].([]string), []string{"put", "put"}) {
		t.Fatal(got)
	}
	assistantFolderLS(f, sent, 1, "", true, 0)
	assistantFolderLS(f, sent, 2, "素材/资料", true, 2)
	var usage station.DuReply
	out := assistantFolderOutput(f, sent, 2, "du", "--json")
	if json.Unmarshal([]byte(out), &usage) != nil || usage != (station.DuReply{Files: 2, Dirs: 2, Bytes: 9}) {
		t.Fatal(out)
	}
	f.reject(pcObservation(sent, "run", "ZIP打包", x, y, "--bg"))
	f.reject(pcObservation(sent, "--站", "2", "run", "ZIP打包", x, x))
	f.reject(pcObservation(sent, "--站", "2", "run", "ZIP打包", y, nativeInput+a.Name))
	run := pcObservation(sent, "--站", "2", "run", "ZIP打包", y, x, "--bg")
	r := f.send(run, "submitted")
	if r["slot"] != 2 || !slices.Equal(r["requests"].([]string), []string{"run"}) {
		t.Fatal("station files retransmitted", r)
	}
	job := r["job"].(string)
	f.reject(run)
	f.reject(pcObservation(sent, "--站", "2", "put", "-f", nativeInput+b.Name, x))
	f.send(pcObservation(sent, "wait", job), "completed")
	f.restart()
	if len(f.z.slots) != 0 {
		t.Fatal("replay created a worker")
	}
	assistantPutClaim(f, sent, job, b, a)
}

func TestAssistantPutForceAndSubset(t *testing.T) {
	f := collectionStart(t, false)
	a, b := labFile{Name: "a.txt", Data: []byte("ABC")}, labFile{Name: "b.txt", Data: []byte("replacement")}
	sent := assistantPutTurn(f, "codex", a, b)
	const alias = "素材/别名.txt"
	one := func(args ...string) row { return assistantPut(f, sent, 1, []string{alias}, []int64{3}, args...) }
	one(nativeInput+a.Name, alias)
	same := one(nativeInput+a.Name, alias)
	if same["stdout"] != "电脑上的 「素材/别名.txt」 已经是同样的内容，没有再传" ||
		!slices.Equal(same["requests"].([]string), []string{"put"}) {
		t.Fatal("missing identical-content acknowledgement", same)
	}
	f.reject(pcObservation(sent, "put", nativeInput+b.Name, alias))
	f.reject(pcObservation(sent, "put", "-f", nativeInput+b.Name, "素材/别名.csv"))
	assistantFolderDU(f, sent, "", 1, 1, 3)
	assistantPut(f, sent, 1, []string{alias}, []int64{int64(len(b.Data))}, "--force", nativeInput+b.Name, alias)
	assistantFolderDU(f, sent, alias, 1, 0, int64(len(b.Data)))
	assistantFolderLS(f, sent, 1, "素材", true, 1)
	digest := digestFile(b.Data)
	done := f.send(pcObservation(sent, "run", "文件校验", alias, digest), "completed")
	if slices.Contains(done["requests"].([]string), "put") || !strings.Contains(done["result"].(string), digest) ||
		!strings.Contains(done["result"].(string), "别名.txt") {
		t.Fatal("wrong checksum or resubmission", done)
	}
	f.restart()
	f.send(zoneInput{Op: "assistant", ID: sent["id"].(string), Assistant: &assistantInput{UseResult: true}}, "assistant")
}

func TestAssistantPutScopeAndRevocation(t *testing.T) {
	f := collectionStart(t, false)
	a := assistantFolderTurn(f, "codex", "甲.txt", "first")
	b := assistantFolderTurn(f, "claude", "乙.txt", "second")
	const dest = "素材/甲区/结果.txt"
	put := pcObservation(a, "put", nativeInput+"甲.txt", dest)
	f.reject(pcObservation(b, "put", nativeInput+"甲.txt", dest))
	f.reject(pcObservation(a, "--站", "2", "put", nativeInput+"甲.txt", dest))
	f.reject(pcObservation(a, "--站", "3", "put", nativeInput+"甲.txt", dest))
	wrong := pcObservation(a, "put", nativeInput+"甲.txt", dest)
	wrong.PC.Handle = b["handle"].(string)
	f.reject(wrong)
	if len(f.z.slots) != 0 {
		t.Fatal("invalid request started a worker")
	}
	assistantPut(f, a, 1, []string{dest}, []int64{5}, nativeInput+"甲.txt", dest)
	assistantFolderLS(f, b, 1, "", true, 0)
	assistantFolderDU(f, b, "", 0, 0, 0)
	f.reject(pcObservation(b, "ls", dest))
	f.reject(pcObservation(b, "run", "文件校验", dest))
	// The same logical destination can exist in two turns on one station.
	assistantPut(f, b, 1, []string{dest}, []int64{6}, nativeInput+"乙.txt", dest)
	assistantFolderDU(f, b, dest, 1, 0, 6)
	assistantFolderDU(f, a, dest, 1, 0, 5)
	reject := func() {
		t.Helper()
		before := len(f.z.history.Events)
		f.reject(put)
		f.reject(pcObservation(a, "du", dest))
		f.reject(pcObservation(a, "run", "文件校验", dest))
		if len(f.z.history.Events) != before {
			t.Fatal("denial changed history")
		}
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	reject()
	f.send(zoneInput{Op: "file-link"}, "file-link")
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	reject()
	f.send(zoneInput{Op: "link"}, "linked")
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":[]}`, 200)
	reject()
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
	assistantFolderDU(f, a, dest, 1, 0, 5)
	for _, pair := range []struct {
		sent row
		body string
	}{{a, "first"}, {b, "second"}} {
		hash := digestFile([]byte(pair.body))
		done := f.send(pcObservation(pair.sent, "run", "文件校验", dest, hash), "completed")
		if !strings.Contains(done["result"].(string), hash) || slices.Contains(done["requests"].([]string), "put") {
			t.Fatal("read another turn's bytes or retransmitted", done)
		}
	}
}

func TestAssistantPutRenamedZIPSubset(t *testing.T) {
	f := collectionStart(t, false)
	a := labFile{Name: "a.txt", Data: []byte("first")}
	b := labFile{Name: "b.txt", Data: []byte("second")}
	sent := assistantPutTurn(f, "codex", a, b)
	const alias = "素材/资料/选中.txt"
	f.reject(pcObservation(sent, "put", nativeInput+a.Name, nativeInput+b.Name, alias))
	assistantPut(f, sent, 1, []string{alias}, []int64{5}, "--", nativeInput+a.Name, alias)
	assistantPut(f, sent, 1, []string{alias}, []int64{6}, "-f", nativeInput+b.Name, alias)
	assistantPut(f, sent, 1, []string{"素材/资料/a.txt"}, []int64{5}, nativeInput+a.Name, "素材/资料/")
	assistantFolderDU(f, sent, "素材/资料", 2, 0, 11)
	run := f.send(pcObservation(sent, "run", "ZIP打包", alias, "--bg"), "submitted")
	if !slices.Equal(run["requests"].([]string), []string{"run"}) {
		t.Fatal(run)
	}
	job := run["job"].(string)
	f.send(pcObservation(sent, "wait", job), "completed")
	assistantPutRoots(f, sent)
	result := assistantFolderLS(f, sent, 1, "成果", true, 1)[0]
	if result.Name != "packed-"+job+".zip" || result.Size <= 0 {
		t.Fatal(result)
	}
	assistantFolderDU(f, sent, "", 3, 3, 11+result.Size)
	assistantFolderDU(f, sent, "素材/资料", 2, 0, 11)
	assistantPutClaim(f, sent, job, labFile{Name: "选中.txt", Data: b.Data})
}

func assistantPutRoots(f *collectionFlow, sent row) {
	f.t.Helper()
	entries := assistantFolderLS(f, sent, 1, "", true, 2)
	names := map[string]bool{}
	for _, e := range entries {
		names[e.Name] = e.Dir
	}
	if !names["素材"] || !names["成果"] {
		f.t.Fatal("wrong merged roots", entries)
	}
}

func TestAssistantPutUnpackGetAndColdClaim(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"outAuto":false}`, "")
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	const member = "明细/汇总.txt"
	const body = "分项核对 37"
	w, err := z.Create(member)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(w, body); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	const input = "入件.zip"
	const logical = "素材/资料/压缩包.zip"
	sent := assistantFolderTurn(f, "codex", input, data.String())
	assistantPut(f, sent, 1, []string{logical}, []int64{int64(data.Len())}, nativeInput+input, logical)
	done := f.send(pcObservation(sent, "run", "ZIP解包", logical), "completed")
	trace := done["requests"].([]string)
	if len(trace) == 0 || trace[0] != "run" || slices.Contains(trace, "get") || slices.Contains(trace, "put") {
		t.Fatal("unexpected transfer during unpack", done)
	}
	job := done["job"].(string)
	dir := "成果/unpacked-" + job
	file := dir + "/" + member
	assistantPutRoots(f, sent)
	assistantFolderDU(f, sent, "", 2, 5, int64(data.Len()+len(body)))
	assistantFolderDU(f, sent, dir, 1, 1, int64(len(body)))
	if got := assistantFolderLS(f, sent, 1, file, false, 1)[0]; got.Name != "汇总.txt" || got.Size != int64(len(body)) {
		t.Fatal(got)
	}
	f.reject(pcObservation(sent, "get", logical))
	get := pcObservation(sent, "get", file, "data/transfer/out/清单.txt")
	r := f.send(get, "pc-get")
	if r["job"] != job || r["path"] != file || r["name"] != "清单.txt" || r["sha256"] != digestFile([]byte(body)) {
		t.Fatal(r)
	}
	f.reject(get)
	f.restart()
	assistantFolderLS(f, sent, 1, "", true, 0)
	f.reject(get)
	f.send(zoneInput{Op: "assistant", ID: get.ID, Assistant: &assistantInput{UseResult: true}}, "assistant")
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	note := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	offer, ok := note["file"].(wxbridge.FileDecision)
	if !ok || offer.Name != "清单.txt" || offer.Status != "offered" || note["to"] != "主控" || note["request"] != get.ID {
		t.Fatal(note)
	}
	f.send(zoneInput{Op: "ack", ID: note["id"].(string)}, "ack")
	reply := f.send(dispatchMsg("claim", "/取 清单.txt"), "reply")
	result, ok := reply["attachment"].(*labFile)
	if !ok || result.Name != "清单.txt" || string(result.Data) != body {
		t.Fatal(reply)
	}
}

func TestAssistantPutRejectedInputs(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantFolderTurn(f, "codex", "a.txt", "data")
	const source = nativeInput + "a.txt"
	const dest = "素材/资料/"
	before := len(f.z.history.Events)
	for _, args := range [][]string{
		nil, {source}, {"a.txt", dest}, {"/tmp/a.txt", dest}, {`C:\数据\a.txt`, dest}, {nativeInput + "../a.txt", dest},
		{nativeInput + "other.txt", dest}, {source, source, dest}, {source, nativeInput + "other.txt", dest},
		{source, "../素材/x.txt"}, {source, "素材/../其他/a.txt"}, {source, "成果/a.txt"}, {source, `C:\资料\a.txt`},
		{source, "素材/结果.csv"}, {source, "素材/内部.传输中"}, {source, "素材/子目录\\a.txt"},
		{"--json", source, dest}, {"--recursive", source, dest}, {"-r", source, dest}, {"--", source, "-f", dest},
	} {
		f.reject(pcObservation(sent, append([]string{"put"}, args...)...))
	}
	f.reject(zoneInput{Op: "pc-put", ID: sent["id"].(string), Params: []string{source, dest}})
	if before != len(f.z.history.Events) || len(f.z.slots) != 0 {
		t.Fatal("invalid uploads changed persistent state or created workers")
	}
	assistantFolderLS(f, sent, 1, "", true, 0)
	// The destination is a logical path on the station. A leading slash
	// has the same meaning as in ls/du and never selects a host directory.
	assistantPut(f, sent, 1, []string{"tmp/a.txt"}, []int64{4}, source, "/tmp/a.txt")
	assistantFolderDU(f, sent, "tmp/a.txt", 1, 0, 4)
}

func TestAssistantPutValidateBatchBeforeWriting(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantPutTurn(f, "codex", labFile{Name: "a.txt", Data: []byte("abc")}, labFile{Name: "b.txt", Data: []byte("xyz")})
	const a, b = nativeInput + "a.txt", nativeInput + "b.txt"
	const dest = "素材/Folder/b.txt"
	assistantPut(f, sent, 1, []string{dest}, []int64{3}, a, dest)
	// The second input conflicts with the existing destination. The first
	// must not become visible as a side effect of rejecting this batch.
	f.reject(pcObservation(sent, "put", a, b, "素材/Folder/"))
	f.reject(pcObservation(sent, "ls", "素材/Folder/a.txt"))
	for _, target := range []string{"素材/folder/extra.txt", "素材/Folder/B.txt", dest + "/extra.txt"} {
		f.reject(pcObservation(sent, "put", "--force", b, target))
	}
	assistantFolderDU(f, sent, "", 1, 2, 3)
	if got := assistantFolderLS(f, sent, 1, "素材/Folder", true, 1)[0]; got.Name != "b.txt" {
		t.Fatal(got)
	}
}

func TestAssistantPutRootDestination(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantFolderTurn(f, "codex", "根目录.txt", "hello")
	assistantPut(f, sent, 1, []string{"根目录.txt"}, []int64{5}, nativeInput+"根目录.txt", ".")
	assistantFolderDU(f, sent, "", 1, 0, 5)
	// cmd_run requires a slash in ZIP and checksum inputs even though
	// cmd_put accepts the station root as the destination.
	f.reject(pcObservation(sent, "run", "文件校验", "根目录.txt"))
	f.reject(pcObservation(sent, "run", "ZIP打包", "根目录.txt"))
}

func TestAssistantPutLimitAndColdRestart(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantFolderTurn(f, "codex", "a.txt", "data")
	const source = nativeInput + "a.txt"
	for i := 1; i <= 5; i++ {
		dest := fmt.Sprintf("素材/资料/第%d份.txt", i)
		assistantPut(f, sent, 1, []string{dest}, []int64{4}, source, dest)
	}
	f.reject(pcObservation(sent, "put", source, "素材/第六份.txt"))
	assistantFolderDU(f, sent, "", 5, 2, 20)
	f.restart()
	assistantFolderLS(f, sent, 1, "", true, 0)
	f.reject(pcObservation(sent, "run", "文件校验", "素材/资料/第1份.txt"))
	if len(f.z.slots) != 0 {
		t.Fatal("cold replay recreated the old station")
	}
	assistantPut(f, sent, 1, []string{"素材/a.txt"}, []int64{4}, source, "素材/")
	assistantFolderDU(f, sent, "", 1, 1, 4)
}

func TestAssistantPutBlocks(t *testing.T) {
	f := collectionStart(t, false)
	body := strings.Repeat("x", station.InlineBytes+107)
	sent := assistantFolderTurn(f, "codex", "大文件.txt", body)
	const dest = "素材/副本.txt"
	put := func() row {
		return assistantPut(f, sent, 1, []string{dest}, []int64{int64(len(body))}, nativeInput+"大文件.txt", dest)
	}
	r := put()
	if !slices.Equal(r["requests"].([]string), []string{"put", "xfer.pc", "chunk", "commit"}) {
		t.Fatal(r)
	}
	if same := put(); !slices.Equal(same["requests"].([]string), []string{"put"}) {
		t.Fatal("retransmitted identical blocks", same)
	}
	assistantFolderDU(f, sent, dest, 1, 0, int64(len(body)))
	// The station may reuse blocks by digest across requests. Its physical
	// storage path and the first request's logical name must remain private.
	other := assistantFolderTurn(f, "claude", "另一份.txt", body)
	const target = "素材/独立文件.txt"
	copied := assistantPut(f, other, 1, []string{target}, []int64{int64(len(body))}, nativeInput+"另一份.txt", target)
	raw, err := json.Marshal(copied)
	if err != nil || bytes.Contains(raw, []byte("副本.txt")) || bytes.Contains(raw, []byte("批次-")) ||
		bytes.Contains(raw, []byte(sent["id"].(string))) {
		t.Fatal("shared-content lookup exposed a foreign path", copied, err)
	}
	f.reject(pcObservation(other, "ls", dest))
	assistantFolderDU(f, other, "", 1, 1, int64(len(body)))
}

func TestAssistantPutWorkspaceRestart(t *testing.T) {
	p := newTestSupervisor(t, false)
	supervisedStep(t, p, inboundMsg("doc", "a.txt", "data", 0), "buffer")
	supervisedStep(t, p, dispatchMsg("caption", "@codex 打包"), "buffer")
	flushed := supervisedStep(t, p, zoneInput{Op: "advance", Seconds: 4}, "flushed")
	id := flushed["items"].([]any)[0].(map[string]any)["id"].(string)
	sent := supervisedStep(t, p, assistCommand(id, ""), "assistant")
	before := p.committed
	const dest = "素材/子目录/改名.txt"
	supervisedStep(t, p, pcObservation(sent, "put", nativeInput+"a.txt", dest), "pc-put")
	if p.committed != before || len(p.stations) != 1 {
		t.Fatal("put changed the transcript, or created extra stations")
	}
	supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
	if got := supervisedStep(t, p, pcObservation(sent, "ls", dest, "--json"), "pc-ls"); !strings.Contains(got["stdout"].(string), "改名.txt") {
		t.Fatal(got)
	}
	run := supervisedStep(t, p, pcObservation(sent, "run", "ZIP打包", dest, "--bg"), "submitted")
	if req := run["requests"].([]any); len(req) != 1 || req[0] != "run" {
		t.Fatal(run)
	}
	supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
	supervisedStep(t, p, pcObservation(sent, "wait", run["job"].(string)), "completed")
}

// Force must reach the registration frame for chunked files too. Recheck
// the actual station digest after replacement using only its logical name.
func TestAssistantPutReplaceBlocks(t *testing.T) {
	f := collectionStart(t, false)
	name := "素材/留存.txt"
	a := labFile{Name: "first.txt", Data: bytes.Repeat([]byte("A"), station.InlineBytes+124)}
	b := labFile{Name: "second.txt", Data: bytes.Repeat([]byte("B"), len(a.Data))}
	sent := assistantPutTurn(f, "codex", a, b)
	put := func(args ...string) row {
		return assistantPut(f, sent, 1, []string{name}, []int64{int64(len(a.Data))}, args...)
	}
	put(nativeInput+a.Name, name)
	f.reject(pcObservation(sent, "put", nativeInput+b.Name, name))
	r := put("-ff", nativeInput+b.Name, name)
	if !slices.Equal(r["requests"].([]string), []string{"put", "xfer.pc", "chunk", "commit"}) {
		t.Fatal(r)
	}
	got := f.send(pcObservation(sent, "run", "文件校验", name, digestFile(b.Data)), "completed")
	if !strings.Contains(got["result"].(string), digestFile(b.Data)) || slices.Contains(got["requests"].([]string), "put") {
		t.Fatal(got)
	}
}
