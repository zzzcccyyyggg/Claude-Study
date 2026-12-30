package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/station"
)

// Observe the public response, including the distinction between a missing
// file ignored by -f and an actual remove operation sent to the station.
func assistantManage(f *collectionFlow, sent row, slot, calls int, args ...string) row {
	f.t.Helper()
	op := args[0]
	if slot != 1 {
		args = append([]string{"--站", fmt.Sprint(slot)}, args...)
	}
	before := len(f.z.history.Events)
	got := f.send(pcObservation(sent, args...), "pc-"+op)
	trace, ok := got["requests"].([]string)
	out, isText := got["stdout"].(string)
	if got["id"] != sent["id"] || got["work"] != f.z.work || got["slot"] != slot || got["exit_code"] != 0 ||
		!ok || len(trace) != calls || !isText || strings.HasSuffix(out, "\n") || (calls == 0) != (out == "") ||
		len(f.z.history.Events) != before {
		f.t.Fatal("unexpected station edit receipt or history", got)
	}
	for _, req := range trace {
		if req != op {
			f.t.Fatal("unexpected extra station operation", trace)
		}
	}
	return got
}

func assistantManageRemove(f *collectionFlow, sent row, calls int, removed int64, args ...string) string {
	f.t.Helper()
	got := assistantManage(f, sent, 1, calls, append([]string{"rm"}, args...)...)
	if got["removed"] != removed {
		f.t.Fatal("wrong item count", got)
	}
	return got["stdout"].(string)
}

func TestAssistantManageRenameAndRun(t *testing.T) {
	f := collectionStart(t, false)
	a := labFile{Name: "a.txt", Data: []byte("first")}
	b := labFile{Name: "b.txt", Data: []byte("second")}
	sent := assistantPutTurn(f, "codex", a, b)
	const old = "素材/初稿"
	const next = "素材/定稿"
	assistantPut(f, sent, 1, []string{old + "/a.txt", old + "/b.txt"}, []int64{5, 6}, nativeInput+a.Name, nativeInput+b.Name, old+"/")
	mv := assistantManage(f, sent, 1, 1, "mv", "--", "./"+old+"/a.txt", "/"+old+"/改名.txt")
	if mv["stdout"] != "已挪好：「素材/初稿/a.txt」 → 「素材/初稿/改名.txt」" {
		t.Fatal(mv)
	}
	assistantManage(f, sent, 1, 1, "mv", old, next)
	f.reject(pcObservation(sent, "ls", old))
	f.reject(pcObservation(sent, "run", "文件校验", next+"/a.txt"))
	f.reject(pcObservation(sent, "run", "文件校验", old+"/改名.txt"))
	assistantFolderDU(f, sent, next, 2, 0, 11)
	assistantFolderDU(f, sent, next+"/改名.txt", 1, 0, 5)
	assistantFolderLS(f, sent, 1, next, true, 2)
	job := f.send(pcObservation(sent, "run", "ZIP打包", next+"/b.txt", next+"/改名.txt", "--bg"), "submitted")
	if !slices.Equal(job["requests"].([]string), []string{"run"}) {
		t.Fatal(job)
	}
	reject := func() {
		t.Helper()
		f.reject(pcObservation(sent, "mv", next, old))
		f.reject(pcObservation(sent, "rm", "-rf", next))
	}
	reject()
	id := job["job"].(string)
	f.send(pcObservation(sent, "wait", id), "completed")
	reject()
	assistantFolderDU(f, sent, next, 2, 0, 11)
	f.restart()
	a.Name = "改名.txt"
	assistantPutClaim(f, sent, id, b, a)
}

func TestAssistantManageEmptyDirectories(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantPutTurn(f, "codex", labFile{Name: "a.txt", Data: []byte("abc")}, labFile{Name: "b.txt", Data: []byte("defg")})
	const src = "素材/来源"
	const dst = "素材/目标"
	const folder = dst + "/目录"
	assistantPut(f, sent, 1, []string{src + "/a.txt"}, []int64{3}, nativeInput+"a.txt", src+"/")
	assistantPut(f, sent, 1, []string{folder + "/b.txt"}, []int64{4}, nativeInput+"b.txt", folder+"/")
	move := assistantManage(f, sent, 1, 1, "mv", src+"/a.txt", folder+"/")
	if move["stdout"] != "已挪好：「素材/来源/a.txt」 → 「素材/目标/目录/a.txt」" {
		t.Fatal(move)
	}
	assistantFolderLS(f, sent, 1, src, true, 0)
	assistantFolderDU(f, sent, src, 0, 0, 0)
	assistantFolderDU(f, sent, "", 2, 4, 7)
	assistantManage(f, sent, 1, 1, "mv", folder, src+"/")
	assistantFolderLS(f, sent, 1, dst, true, 0)
	assistantFolderLS(f, sent, 1, src+"/目录", true, 2)
	assistantFolderDU(f, sent, src, 2, 1, 7)
	assistantFolderDU(f, sent, "素材", 2, 3, 7)
	f.reject(pcObservation(sent, "rm", dst))
	assistantManageRemove(f, sent, 1, 1, "-R", dst)
	f.reject(pcObservation(sent, "ls", dst))
	assistantFolderDU(f, sent, "", 2, 3, 7)
	out := assistantManageRemove(f, sent, 1, 4, "--recursive", src)
	if out != "已删除 「素材/来源」（连同里面的 3 项）" {
		t.Fatal(out)
	}
	assistantFolderDU(f, sent, "", 0, 1, 0)
	assistantFolderLS(f, sent, 1, "素材", true, 0)
	// Removing all files does not close the turn or consume the input.
	assistantPut(f, sent, 1, []string{"素材/a.txt"}, []int64{3}, nativeInput+"a.txt", "素材/")
	assistantFolderDU(f, sent, "", 1, 1, 3)
}

func TestAssistantManageMultiRemove(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantFolderTurn(f, "codex", "a.txt", "hello")
	const source = nativeInput + "a.txt"
	const base = "素材/资料/"
	for _, dst := range []string{base + "甲.txt", base + "乙.txt", base + "旧/丙.txt"} {
		assistantPut(f, sent, 1, []string{dst}, []int64{5}, source, dst)
	}
	f.reject(pcObservation(sent, "rm", base+"缺失.txt"))
	if out := assistantManageRemove(f, sent, 0, 0, "--force", base+"缺失.txt"); out != "" {
		t.Fatal(out)
	}
	got := assistantManageRemove(f, sent, 2, 2, "-f", base+"甲.txt", base+"缺失.txt", base+"乙.txt")
	if got != "已删除 「素材/资料/甲.txt」\n已删除 「素材/资料/乙.txt」" {
		t.Fatal(got)
	}
	assistantFolderDU(f, sent, "", 1, 3, 5)
	assistantManageRemove(f, sent, 1, 2, "-rf", base+"旧", base+"缺失")
	assistantFolderLS(f, sent, 1, "素材/资料", true, 0)
	assistantManageRemove(f, sent, 1, 1, "-r", "--", "素材/资料")
	assistantFolderDU(f, sent, "", 0, 1, 0)
	f.reject(pcObservation(sent, "run", "文件校验", base+"甲.txt"))
}

func TestAssistantManageRefusals(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantFolderTurn(f, "codex", "a.txt", "hello")
	const src = "素材/资料/a.txt"
	const dst = "素材/资料/b.txt"
	assistantPut(f, sent, 1, []string{src}, []int64{5}, nativeInput+"a.txt", src)
	assistantPut(f, sent, 1, []string{dst}, []int64{5}, nativeInput+"a.txt", dst)
	n := len(f.z.history.Events)
	for _, protected := range []string{"", ".", "/", "素材", "成果", "项目", "工具箱"} {
		f.reject(pcObservation(sent, "rm", "-rf", protected))
		f.reject(pcObservation(sent, "mv", protected, "其他"))
	}
	for _, args := range [][]string{
		{"mv"}, {"mv", src}, {"mv", src, dst, "extra"}, {"mv", "-f", src, dst}, {"mv", src, src}, {"mv", src, dst},
		{"mv", "素材/资料", "素材/资料/子目录"}, {"mv", src, "素材/不存在/c.txt"}, {"mv", src, "素材/资料/c.csv"},
		{"mv", src, "成果/x.txt"}, {"mv", src, "素材/../x.txt"}, {"mv", "素材/资料/未知.txt", "素材/x.txt"},
		{"rm"}, {"rm", "--force"}, {"rm", "--unknown", src}, {"rm", "-f", "素材/资料"}, {"rm", "../素材/资料/a.txt"},
		{"rm", "-f", `C:\其他\a.txt`}, {"rm", nativeInput + "a.txt"},
	} {
		f.reject(pcObservation(sent, args...))
	}
	f.reject(zoneInput{Op: "pc-rm", ID: sent["id"].(string), Params: []string{src}})
	f.reject(zoneInput{Op: "pc-mv", ID: sent["id"].(string), Params: []string{src, dst}})
	if n != len(f.z.history.Events) {
		t.Fatal("rejected edit changed history")
	}
	assistantFolderLS(f, sent, 1, "素材/资料", true, 2)
	assistantFolderDU(f, sent, "", 2, 2, 10)
}

func TestAssistantManagePrivateScope(t *testing.T) {
	f := collectionStart(t, false)
	a := assistantFolderTurn(f, "codex", "a.txt", "AAA")
	b := assistantFolderTurn(f, "claude", "b.txt", "BBBB")
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	const shared = "素材/同名.txt"
	const changed = "素材/改名.txt"
	assistantPut(f, a, 2, []string{shared}, []int64{3}, nativeInput+"a.txt", shared)
	f.reject(pcObservation(a, "mv", shared, changed))
	f.reject(pcObservation(b, "--站", "2", "rm", shared))
	f.reject(pcObservation(b, "--站", "2", "mv", shared, changed))
	assistantPut(f, b, 2, []string{shared}, []int64{4}, nativeInput+"b.txt", shared)
	wrong := pcObservation(a, "--站", "2", "rm", shared)
	wrong.PC.Handle = b["handle"].(string)
	f.reject(wrong)
	blocked := func() {
		t.Helper()
		f.reject(pcObservation(a, "--站", "2", "mv", shared, changed))
		f.reject(pcObservation(a, "--站", "2", "rm", shared))
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	blocked()
	f.send(zoneInput{Op: "file-link"}, "file-link")
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	blocked()
	f.send(zoneInput{Op: "link"}, "linked")
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":[]}`, 200)
	blocked()
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
	assistantManage(f, a, 2, 1, "mv", shared, changed)
	if e := assistantFolderLS(f, a, 2, changed, false, 1)[0]; e.Size != 3 {
		t.Fatal(e)
	}
	f.reject(pcObservation(b, "--站", "2", "ls", changed))
	assistantManage(f, a, 2, 1, "rm", changed)
	if e := assistantFolderLS(f, b, 2, shared, false, 1)[0]; e.Size != 4 {
		t.Fatal(e)
	}
}

func TestAssistantManageUnboundSibling(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantFolderTurn(f, "codex", "a.txt", "bound")
	const parent = "素材/本轮"
	const dir = parent + "/明细"
	const owned = dir + "/a.txt"
	const foreign = dir + "/外部.txt"
	assistantPut(f, sent, 1, []string{owned}, []int64{5}, nativeInput+"a.txt", owned)
	s := f.z.slots[1]
	batch := s.pcStageFor(sent["id"].(string))
	if batch == nil || batch.prefix == "" {
		t.Fatal("missing private station directory")
	}
	// Only the fixture writes the unbound file directly. It must remain
	// invisible to this turn, but prevent edits that affect its parent.
	data := []byte("independent")
	q := proto.PutReq{Path: batch.prefix + foreign, Size: int64(len(data)), Sha256: digestFile(data), Data: data}
	var put proto.PutReply
	if err := s.call(&labTask{}, "put", q, &put); err != nil || !put.Done {
		t.Fatal("failed to prepare an unbound sibling", err)
	}
	before := len(f.z.history.Events)
	for _, tree := range []string{dir, parent} {
		f.reject(pcObservation(sent, "mv", tree, "素材/改名"))
		f.reject(pcObservation(sent, "rm", "-rf", tree))
	}
	f.reject(pcObservation(sent, "ls", foreign))
	if visible := assistantFolderLS(f, sent, 1, dir, true, 1)[0]; visible.Name != "a.txt" || visible.Size != 5 {
		t.Fatal("unbound sibling became visible", visible)
	}
	assistantFolderDU(f, sent, parent, 1, 1, 5)
	var actual station.LsReply
	if err := s.call(&labTask{}, "ls", station.PathReq{Path: batch.prefix + dir}, &actual); err != nil || !actual.Dir || len(actual.Entries) != 2 {
		t.Fatal("a refused change affected live files", actual, err)
	}
	if len(f.z.history.Events) != before {
		t.Fatal("refused changes altered history")
	}
}

func TestAssistantManageWorkspaceRestart(t *testing.T) {
	p := newTestSupervisor(t, false)
	supervisedStep(t, p, inboundMsg("doc", "a.txt", "hello", 0), "buffer")
	supervisedStep(t, p, dispatchMsg("caption", "@codex 校验"), "buffer")
	flushed := supervisedStep(t, p, zoneInput{Op: "advance", Seconds: 4}, "flushed")
	id := flushed["items"].([]any)[0].(map[string]any)["id"].(string)
	sent := supervisedStep(t, p, assistCommand(id, ""), "assistant")
	before := p.committed
	const src = "素材/目录/a.txt"
	const dst = "素材/b.txt"
	supervisedStep(t, p, pcObservation(sent, "put", nativeInput+"a.txt", src), "pc-put")
	supervisedStep(t, p, pcObservation(sent, "mv", src, dst), "pc-mv")
	supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
	supervisedStep(t, p, pcObservation(sent, "ls", src), "error")
	supervisedStep(t, p, pcObservation(sent, "rm", "-R", "素材/目录"), "pc-rm")
	supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
	supervisedStep(t, p, pcObservation(sent, "ls", "素材/目录"), "error")
	if before != p.committed || len(p.stations) != 1 {
		t.Fatal("edit wrote history or changed workers")
	}
	digest := digestFile([]byte("hello"))
	out := supervisedStep(t, p, pcObservation(sent, "run", "文件校验", dst, digest), "completed")
	if !strings.Contains(out["result"].(string), digest) {
		t.Fatal(out)
	}
}
