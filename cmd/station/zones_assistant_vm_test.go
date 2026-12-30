package main

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/wxbridge"
)

func TestAssistantTasksCatalogAndSelection(t *testing.T) {
	f := collectionStart(t, false)
	f.send(collectionMsg("catalog"), "forward")
	sent := tickSent(f)
	// The task names follow the CLI help order, including its mixed-case names.
	const names = "自检、工具自检、表格概览、表格统计、表格查询、表格转Excel、视频信息、视频抽帧、视频截取、视频转码、视频预览、视频缩略图、提取音频、视频拼接、按剪辑单渲染、加字幕、响度统一、音频切分、图片改尺寸、图片转格式、图片裁剪、图片批量、文档转Word、文档转PDF、PDF合并、PDF拆分、PDF转图片、字幕直显、语音转文字、OCR文字识别、图片放大、ZIP打包、ZIP解包、文件校验"
	check := func(slot int, args ...string) {
		t.Helper()
		n := len(f.z.history.Events)
		r := f.send(pcObservation(sent, args...), "pc-tasks")
		tasks, ok := r["tasks"].([]string)
		out, _ := r["stdout"].(string)
		if !ok || len(tasks) != 34 || !slices.Equal(tasks, strings.Split(names, "、")) ||
			r["work"] != "ws01" || r["slot"] != slot || r["exit_code"] != 0 || out == "" || strings.HasSuffix(out, "\n") {
			t.Fatal("unexpected task catalog", r)
		}
		for _, task := range tasks {
			if !strings.Contains(out, task) {
				t.Fatalf("missing %q in help %q", task, out)
			}
		}
		if len(f.z.history.Events) != n || len(f.z.slots) != 0 {
			t.Fatal("listing tasks started a worker or wrote history")
		}
		tasks[0] = "changed by caller"
	}
	check(1, "tasks")
	f.reject(pcObservation(sent, "--站", "2", "tasks"))
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	check(2, "--站", "2", "tasks")
	check(1, "tasks")
	f.send(pcObservation(sent, "用", "2"), "selected")
	f.restart()
	check(2, "tasks")
}

func TestAssistantTasksAuthorizationAndUsage(t *testing.T) {
	f := collectionStart(t, false)
	f.send(collectionMsg("catalog"), "forward")
	sent := tickSent(f)
	n := len(f.z.history.Events)
	for _, args := range [][]string{{"tasks", "--json"}, {"tasks", "--"}, {"tasks", "自检"}, {"tasks", "--bg"}, {"--站", "3", "tasks"}} {
		f.reject(pcObservation(sent, args...))
	}
	f.reject(zoneInput{Op: "pc-tasks"})
	bad := pcObservation(sent, "tasks")
	bad.PC.Handle += "_other"
	f.reject(bad)
	if len(f.z.history.Events) != n || len(f.z.slots) != 0 {
		t.Fatal("invalid catalog query changed station state")
	}
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	f.reject(pcObservation(sent, "tasks"))
	f.send(zoneInput{Op: "link"}, "linked")
	f.send(pcObservation(sent, "tasks"), "pc-tasks")
	f.send(assistCommand(sent["id"].(string), "已完成"), "assistant")
	f.reject(pcObservation(sent, "tasks"))
}

const (
	assistantVMSource = "素材/资料/汇总.txt"
	assistantVMGuest  = "子目录/汇总.txt"
)

// The files and contacts are synthetic. vmRouteFlow uses an ephemeral file-only
// guest on the local pipe. No guest image, login or network socket is needed.
func assistantVMSent(f *collectionFlow, key, peer, body string, slot int) row {
	f.t.Helper()
	v := enqueueVMFile(f, key, peer, body)
	sent := f.send(assistCommand(v.id, ""), "assistant")
	if sent["next"] != "wait" || sent["can_compute"] != true {
		f.t.Fatal(sent)
	}
	if slot != 0 {
		put := assistantVMCommand(f, sent, slot, "pc-put", "put", nativeInput+v.name, assistantVMSource)
		if !slices.Equal(put["paths"].([]string), []string{assistantVMSource}) {
			f.t.Fatal(put)
		}
	}
	return sent
}

func assistantVMCommand(f *collectionFlow, sent row, slot int, action string, args ...string) row {
	f.t.Helper()
	if slot != 1 {
		args = append([]string{"--站", fmt.Sprint(slot)}, args...)
	}
	r := f.send(pcObservation(sent, args...), action)
	out, ok := r["stdout"].(string)
	if !ok || out == "" || strings.HasSuffix(out, "\n") || r["slot"] != slot || r["work"] != "ws01" || r["exit_code"] != 0 {
		f.t.Fatalf("unexpected result for pc %v: %v", args, r)
	}
	if action != "pc-ls" && action != "pc-du" && r["id"] != sent["id"] {
		f.t.Fatal("wrong turn", r)
	}
	return r
}

func assistantVMCopy(f *collectionFlow, sent row, slot int, op, body, guest string, args ...string) row {
	f.t.Helper()
	r := assistantVMCommand(f, sent, slot, "pc-vm-"+op, append([]string{"vm"}, args...)...)
	trace, ok := r["requests"].([]string)
	dest, _ := r["path"].(string)
	if !ok || !slices.Contains(trace, "vm.files."+op) || slices.Contains(trace, "get") || slices.Contains(trace, "put") ||
		r["bytes"] != len(body) && r["bytes"] != int64(len(body)) {
		f.t.Fatal("unexpected guest copy trace or count", r)
	}
	switch op {
	case "put":
		if dest != "/home/dev/"+guest || r["stdout"] != fmt.Sprintf("已放到 %s\n%d B", dest, len(body)) {
			f.t.Fatal("wrong guest destination", r)
		}
	case "get":
		renamed, ok := r["renamed"].(bool)
		want := fmt.Sprintf("已保存到 %s\n%d B", dest, len(body))
		if renamed {
			want += "（已使用新的安全文件名）"
		}
		if !ok || !vmResultMatches("/home/dev/"+guest, vmCopyReceipt{Path: dest, Renamed: renamed}) || r["stdout"] != want {
			f.t.Fatal("wrong station result", r)
		}
	}
	return r
}

func assistantVMLookup(f *collectionFlow, sent row, slot int, file, body string) {
	f.t.Helper()
	ls := assistantVMCommand(f, sent, slot, "pc-ls", "ls", "成果", "--json")
	var l station.LsReply
	if err := json.Unmarshal([]byte(ls["stdout"].(string)), &l); err != nil || l.Path != "成果" || !l.Dir || len(l.Entries) != 1 || l.Entries[0].Name != path.Base(file) || l.Entries[0].Size != int64(len(body)) {
		f.t.Fatal("unexpected VM output directory", ls, err)
	}
	du := assistantVMCommand(f, sent, slot, "pc-du", "du", "--json", "成果")
	var d station.DuReply
	if err := json.Unmarshal([]byte(du["stdout"].(string)), &d); err != nil || d != (station.DuReply{Path: "成果", Files: 1, Bytes: int64(len(body))}) {
		f.t.Fatal("unexpected VM output usage", du, err)
	}
}

func assistantVMFetch(f *collectionFlow, sent row, slot int, file, body, alias string) string {
	f.t.Helper()
	args := []string{"get", file}
	name := path.Base(file)
	if alias != "" {
		args = append(args, "data/transfer/out/"+alias)
		name = alias
	}
	r := assistantVMCommand(f, sent, slot, "pc-get", args...)
	req, _ := r["requests"].([]string)
	if r["path"] != file || r["name"] != name || r["size"] != len(body) && r["size"] != int64(len(body)) ||
		r["sha256"] != digestFile([]byte(body)) || !slices.Contains(req, "get") || slices.Contains(req, "vm.files.get") {
		f.t.Fatal("unexpected fetch result", r)
	}
	return name
}

func assistantVMClaim(f *collectionFlow, sent row, peer, name, body string) {
	f.t.Helper()
	id := sent["id"].(string)
	final := f.send(zoneInput{Op: "assistant", ID: id, Assistant: &assistantInput{UseResult: true}}, "assistant")
	if final["next"] != "completed" || final["handle"] != sent["handle"] {
		f.t.Fatal("wrong recipient terminal", final)
	}
	f.inFlush(3)
	note := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	offer, ok := note["file"].(wxbridge.FileDecision)
	if !ok || offer.Name != name || offer.Status != "offered" || note["request"] != id || note["to"] != peer {
		f.t.Fatal("missing original private offer", note)
	}
	f.send(zoneInput{Op: "ack", ID: note["id"].(string)}, "ack")
	claim := dispatchMsg("claim-"+id, "/取 "+name)
	claim.Message.Title = peer
	reply := f.send(claim, "reply")
	file, ok := reply["attachment"].(*labFile)
	if !ok || file.Name != name || string(file.Data) != body {
		f.t.Fatal("wrong file returned to the sender", reply)
	}
	f.reject(pcObservation(sent, "vm", "取", assistantVMGuest))
}

func TestAssistantVMPowerCycleAndClaim(t *testing.T) {
	f := vmRouteFlow(t, true)
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	nativeConnection(f, `{"outAuto":false}`, "")
	const text = "第一季度合计 12.50\n"
	sent := assistantVMSent(f, "cycle", "主控", text, 2)
	f.reject(pcObservation(sent, "vm", "放", assistantVMSource, "子目录/"))
	f.reject(pcObservation(sent, "--站", "2", "vm", "取", assistantVMGuest))
	f.reject(pcObservation(sent, "--站", "2", "vm", "stop"))
	put := assistantVMCopy(f, sent, 2, "put", text, assistantVMGuest, "放", "--yes", assistantVMSource, "子目录/")
	if !slices.Contains(put["requests"].([]string), "vm.ensure") {
		t.Fatal("first copy did not start the guest", put)
	}
	f.reject(pcObservation(sent, "vm", "取", assistantVMGuest))
	f.reject(pcObservation(sent, "vm", "stop"))
	assistantVMCommand(f, sent, 2, "pc-mv", "mv", assistantVMSource, "素材/原始.txt")
	f.reject(pcObservation(sent, "--站", "2", "ls", assistantVMSource))
	stop := assistantVMCommand(f, sent, 2, "pc-vm-stop", "vm", "stop")
	if !slices.Equal(stop["requests"].([]string), []string{"vm.stop"}) || stop["state"] != "off" ||
		stop["stdout"] != "Linux 虚拟机已关机" || f.z.slots[2].gateway.LocalStatus().VMState != "off" {
		t.Fatal(stop)
	}
	get := assistantVMCopy(f, sent, 2, "get", text, assistantVMGuest, "取", "--yes", assistantVMGuest)
	trace := get["requests"].([]string)
	if start := slices.Index(trace, "vm.ensure"); start < 0 || start >= slices.Index(trace, "vm.files.get") ||
		get["path"] != "成果/汇总.txt" || get["renamed"] != false {
		t.Fatal("power cycle did not restore the correct file", get)
	}
	file := get["path"].(string)
	assistantVMLookup(f, sent, 2, file, text)
	f.reject(pcObservation(sent, "get", file))
	f.reject(pcObservation(sent, "--站", "2", "get", file, "data/transfer/out/改名.zip"))
	f.reject(pcObservation(sent, "--站", "2", "get", file, "data/transfer/in/原件.txt"))
	name := assistantVMFetch(f, sent, 2, file, text, "改名.txt")
	f.reject(pcObservation(sent, "--站", "2", "get", file))
	if len(f.z.slots) != 1 || f.z.slots[1] != nil {
		t.Fatal("failed command brought station 1 online")
	}
	assistantVMClaim(f, sent, "主控", name, text)
}

func TestAssistantVMSamePathAcrossContacts(t *testing.T) {
	f := vmRouteFlow(t, true)
	nativeConnection(f, `{"outAuto":false}`, "")
	// Equal byte counts and the same logical station and guest names make
	// accidental cross-turn copies detectable by digest and final delivery.
	const a, b = "甲方本地", "乙方本地"
	first := assistantVMSent(f, "first", "主控", a, 1)
	other := assistantVMSent(f, "other", "乙方", b, 1)
	if first["thread"] == other["thread"] || first["id"] == other["id"] || first["handle"] == other["handle"] {
		t.Fatal("expected two independent terminals", first, other)
	}
	assistantVMCopy(f, first, 1, "put", a, assistantVMGuest, "放", assistantVMSource, "/home/dev/"+assistantVMGuest)
	f.reject(pcObservation(other, "vm", "取", assistantVMGuest))
	f.reject(pcObservation(other, "vm", "stop"))
	fake := pcObservation(first, "vm", "取", assistantVMGuest)
	fake.PC.Handle = other["handle"].(string)
	f.reject(fake)
	fake = pcObservation(other, "vm", "取", assistantVMGuest)
	fake.ID = first["id"].(string)
	f.reject(fake)
	assistantVMCopy(f, other, 1, "put", b, assistantVMGuest, "放", assistantVMSource, assistantVMGuest)
	for _, sent := range []row{first, other} {
		f.reject(pcObservation(sent, "vm", "stop"))
	}
	f.send(pcObservation(first, "rm", "-r", "素材/资料"), "pc-rm")
	f.reject(pcObservation(first, "ls", assistantVMSource))
	f.send(pcObservation(other, "ls", assistantVMSource), "pc-ls")
	one := assistantVMCopy(f, first, 1, "get", a, assistantVMGuest, "取", "/home/dev/"+assistantVMGuest)
	p := one["path"].(string)
	f.reject(pcObservation(other, "ls", p))
	f.reject(pcObservation(other, "get", p))
	two := assistantVMCopy(f, other, 1, "get", b, assistantVMGuest, "取", assistantVMGuest)
	q := two["path"].(string)
	assistantVMLookup(f, first, 1, p, a)
	assistantVMLookup(f, other, 1, q, b)
	if p == q || two["renamed"] != true {
		t.Fatal("second result reused an existing station path", one, two)
	}
	f.reject(pcObservation(first, "get", q))
	f.reject(pcObservation(other, "get", p))
	name := assistantVMFetch(f, other, 1, q, b, "乙方.txt")
	assistantVMClaim(f, other, "乙方", name, b)
	name = assistantVMFetch(f, first, 1, p, a, "")
	assistantVMClaim(f, first, "主控", name, a)
}

func TestAssistantVMPolicyRecheckedAtEachStep(t *testing.T) {
	f := vmRouteFlow(t, true)
	const body = "合成附件"
	sent := assistantVMSent(f, "policy", "主控", body, 1)
	put := pcObservation(sent, "vm", "放", assistantVMSource, assistantVMGuest)
	get := pcObservation(sent, "vm", "取", assistantVMGuest)
	stop := pcObservation(sent, "vm", "stop")
	deny := func(qs ...zoneInput) {
		t.Helper()
		f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
		for _, q := range qs {
			f.reject(q)
		}
		f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task","native"]}`, 200)
		f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
		for _, q := range qs {
			f.reject(q)
		}
		f.send(zoneInput{Op: "file-link"}, "file-link")
		f.send(zoneInput{Op: "unlink"}, "unlinked")
		for _, q := range qs {
			f.reject(q)
		}
		f.send(zoneInput{Op: "link"}, "linked")
	}
	deny(put)
	assistantVMCopy(f, sent, 1, "put", body, assistantVMGuest, "放", assistantVMSource, assistantVMGuest)
	deny(stop, get)
	receipt := assistantVMCopy(f, sent, 1, "get", body, assistantVMGuest, "取", assistantVMGuest)
	file := receipt["path"].(string)
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	for _, cmd := range []string{"ls", "du", "get"} {
		f.reject(pcObservation(sent, cmd, file))
	}
	f.send(zoneInput{Op: "file-link"}, "file-link")
	assistantVMFetch(f, sent, 1, file, body, "")
}

func TestAssistantVMPathAndSyntax(t *testing.T) {
	f := vmRouteFlow(t, true)
	const body = "confirmation"
	sent := assistantVMSent(f, "syntax", "主控", body, 0)
	f.reject(pcObservation(sent, "vm", "放", assistantVMSource, "子目录/"))
	f.reject(pcObservation(sent, "vm", "放", nativeInput+"同名.txt", assistantVMGuest))
	if len(f.z.slots) != 0 {
		t.Fatal("invalid source started a worker")
	}
	f.send(pcObservation(sent, "put", nativeInput+"同名.txt", assistantVMSource), "pc-put")
	for _, op := range []string{"pc-vm-get", "pc-vm-put", "pc-vm-stop"} {
		f.reject(zoneInput{Op: op, ID: sent["id"].(string), Slot: 1})
	}
	for _, args := range [][]string{
		{}, {"stop", "--yes"}, {"取"}, {"取", assistantVMGuest, "more"}, {"放", assistantVMSource},
		{"放", "素材/资料", "子目录/"}, {"放", assistantVMSource, "--force", assistantVMGuest},
		{"放", "素材/其他.txt", assistantVMGuest}, {"放", assistantVMSource, assistantVMGuest, "extra"},
		{"放", "../素材/资料/汇总.txt", assistantVMGuest}, {"放", "C:/素材/a.txt", assistantVMGuest},
	} {
		f.reject(pcObservation(sent, append([]string{"vm"}, args...)...))
	}
	for _, target := range []string{"", ".", "..", "../a.txt", "tmp//a.txt", "/tmp/a.txt", "/home/developer/a.txt", "/home/dev/../a.txt", "/home/dev/.pc/private.txt", "a\\b.txt", "C:/a.txt", "a\nb.txt", strings.Repeat("a", 256) + ".txt"} {
		f.reject(pcObservation(sent, "vm", "放", "--yes", assistantVMSource, target))
	}
	const guest = "文件夹/副本.txt"
	assistantVMCopy(f, sent, 1, "put", body, guest, "放", "--", assistantVMSource, guest)
	for _, target := range []string{"文件夹/", "/home/dev", "文件夹/其他.txt", "/home/dev/.pc/private.txt", assistantVMGuest, "../" + guest} {
		f.reject(pcObservation(sent, "vm", "取", "--yes", target))
	}
	file := assistantVMCopy(f, sent, 1, "get", body, guest, "取", "--", guest)["path"].(string)
	if file != "成果/副本.txt" {
		t.Fatal(file)
	}
	assistantVMFetch(f, sent, 1, file, body, "")
}

func TestAssistantVMDisabledInOrdinarySession(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantFolderTurn(f, "codex", "汇总.txt", "ordinary")
	f.send(pcObservation(sent, "put", nativeInput+"汇总.txt", "素材/资料/"), "pc-put")
	n := len(f.z.history.Events)
	deny := func() {
		t.Helper()
		f.reject(pcObservation(sent, "vm", "放", "--yes", assistantVMSource, "子目录/"))
		f.reject(pcObservation(sent, "vm", "取", assistantVMGuest))
		f.reject(pcObservation(sent, "vm", "stop"))
		if len(f.z.history.Events) != n {
			t.Fatal("guest operations leaked into the ordinary history")
		}
	}
	deny()
	f.restart()
	deny()
	if len(f.z.slots) != 0 {
		t.Fatal("guest command started a station after cold restart")
	}
}

func TestAssistantVMStopRespectsPendingFileRoute(t *testing.T) {
	f := vmRouteFlow(t, true)
	const body = "current"
	sent := assistantVMSent(f, "current", "主控", body, 1)
	older := enqueueVMFile(f, "existing", "乙方", "pending")
	older.transfer(f, "put")
	assistantVMCopy(f, sent, 1, "put", body, assistantVMGuest, "放", assistantVMSource, assistantVMGuest)
	// Either front-end must respect a pending copy on the other front-end.
	f.reject(pcObservation(sent, "vm", "stop"))
	f.reject(older.op("stop"))
	older.transfer(f, "get")
	older.receive(f)
	assistantVMCommand(f, sent, 1, "pc-vm-stop", "vm", "stop")
	result := assistantVMCopy(f, sent, 1, "get", body, assistantVMGuest, "取", assistantVMGuest)
	assistantVMFetch(f, sent, 1, result["path"].(string), body, "")
}

func TestAssistantVMResultDigest(t *testing.T) {
	f := vmRouteFlow(t, true)
	const body = "bound"
	sent := assistantVMSent(f, "integrity", "主控", body, 1)
	assistantVMCopy(f, sent, 1, "put", body, assistantVMGuest, "放", assistantVMSource, assistantVMGuest)
	file := assistantVMCopy(f, sent, 1, "get", body, assistantVMGuest, "取", assistantVMGuest)["path"].(string)
	// Simulate a local station edit after the VM copy. A matching filename
	// and byte count must not authorize a different file for this contact.
	replace := func(value string) {
		t.Helper()
		data := []byte(value)
		q := proto.PutReq{Path: file, Size: int64(len(data)), Data: data, Sha256: digestFile(data), Force: true}
		var reply proto.PutReply
		if err := f.z.slots[1].call(&labTask{}, "put", q, &reply); err != nil || !reply.Done {
			t.Fatal("could not prepare fixture", err, reply)
		}
	}
	replace("other")
	f.reject(pcObservation(sent, "get", file))
	f.reject(zoneInput{Op: "dispatch-peek"})
	replace(body)
	assistantVMFetch(f, sent, 1, file, body, "")
}

func TestAssistantVMGuestReplacementAndLimits(t *testing.T) {
	f := vmRouteFlow(t, true)
	const oldBody, newBody = "first", "later"
	sent := assistantPutTurn(f, "codex", labFile{Name: "a.txt", Data: []byte(oldBody)}, labFile{Name: "b.txt", Data: []byte(newBody)})
	f.send(pcObservation(sent, "put", nativeInput+"a.txt", nativeInput+"b.txt", "素材/资料/"), "pc-put")
	const src, dst = "素材/资料/a.txt", "素材/资料/b.txt"
	const name = "副本.txt"
	targets := []string{name, "第二.txt", "第三.txt", "第四.txt", "第五.txt"}
	for _, guest := range targets {
		assistantVMCopy(f, sent, 1, "put", oldBody, guest, "放", src, guest)
	}
	f.reject(pcObservation(sent, "vm", "放", dst, "第六.txt"))
	f.reject(pcObservation(sent, "vm", "取", "第六.txt"))
	// Replacing an existing path does not consume a sixth file slot or leave
	// an unreachable duplicate in the guest.
	st := f.z.slots[1].pcStageFor(sent["id"].(string))
	old := st.guests["/home/dev/"+name]
	assistantVMCopy(f, sent, 1, "put", newBody, name, "放", dst, name)
	if after := st.guests["/home/dev/"+name]; old.private == "" || after.private != old.private || after.meta.digest != digestFile([]byte(newBody)) || len(st.guests) != 5 {
		t.Fatal("replacement failed to reuse its guest destination")
	}
	first := assistantVMCopy(f, sent, 1, "get", newBody, name, "取", name)
	for _, guest := range targets[1:] {
		assistantVMCopy(f, sent, 1, "get", oldBody, guest, "取", guest)
	}
	f.reject(pcObservation(sent, "vm", "取", name))
	du := assistantVMCommand(f, sent, 1, "pc-du", "du", "--json", "成果")
	var d station.DuReply
	if err := json.Unmarshal([]byte(du["stdout"].(string)), &d); err != nil || d != (station.DuReply{Path: "成果", Files: 5, Bytes: int64(len(oldBody)*4 + len(newBody))}) {
		t.Fatal(du, err)
	}
	assistantVMFetch(f, sent, 1, first["path"].(string), newBody, "")
}

func TestAssistantVMResultAsNewSource(t *testing.T) {
	f := vmRouteFlow(t, true)
	const body = "before"
	sent := assistantVMSent(f, "result-source", "主控", body, 1)
	assistantVMCopy(f, sent, 1, "put", body, assistantVMGuest, "放", assistantVMSource, "子目录/")
	result := assistantVMCopy(f, sent, 1, "get", body, assistantVMGuest, "取", assistantVMGuest)["path"].(string)
	const other = "暂存/第二份.txt"
	assistantVMCopy(f, sent, 1, "put", body, other, "放", result, other)
	f.reject(pcObservation(sent, "vm", "放", result, "暂存/第二份.zip"))
	second := assistantVMCopy(f, sent, 1, "get", body, other, "取", other)["path"].(string)
	if second != "成果/第二份.txt" {
		t.Fatal(second)
	}
	root := assistantVMCommand(f, sent, 1, "pc-ls", "ls", "--json")
	var l station.LsReply
	if err := json.Unmarshal([]byte(root["stdout"].(string)), &l); err != nil || len(l.Entries) != 2 || !l.Entries[0].Dir || !l.Entries[1].Dir || l.Entries[0].Name != "成果" || l.Entries[1].Name != "素材" {
		t.Fatal("unexpected top-level guest folders", root, err)
	}
	du := assistantVMCommand(f, sent, 1, "pc-du", "du", "--json")
	var d station.DuReply
	if err := json.Unmarshal([]byte(du["stdout"].(string)), &d); err != nil || d != (station.DuReply{Files: 3, Dirs: 3, Bytes: int64(len(body) * 3)}) {
		t.Fatal("incorrect result + two input directories", du, err)
	}
	assistantVMFetch(f, sent, 1, second, body, "")
}

func TestAssistantVMGuestFileDirectoryConflict(t *testing.T) {
	f := vmRouteFlow(t, true)
	const body = "original"
	sent := assistantVMSent(f, "conflicts", "主控", body, 1)
	// Both endpoints have valid extensions. The only conflict in either
	// direction is an existing file occupying a parent directory.
	const parent = "分组.txt"
	const leaf = parent + "/记录.txt"
	const other = "副本.txt"
	assistantVMCopy(f, sent, 1, "put", body, leaf, "放", assistantVMSource, leaf)
	f.reject(pcObservation(sent, "vm", "放", assistantVMSource, "/home/dev/"+parent))
	f.reject(pcObservation(sent, "vm", "取", parent))
	assistantVMCopy(f, sent, 1, "put", body, other, "放", assistantVMSource, other)
	f.reject(pcObservation(sent, "vm", "放", assistantVMSource, other+"/"))
	f.reject(pcObservation(sent, "vm", "放", assistantVMSource, other+"/文件.txt"))
	f.reject(pcObservation(sent, "vm", "取", other+"/文件.txt"))
	// A textual prefix that stops inside a component is not a parent.
	const adjacent = "副本.txt2/文件.txt"
	assistantVMCopy(f, sent, 1, "put", body, adjacent, "放", assistantVMSource, adjacent)
	for _, name := range []string{leaf, other, adjacent} {
		assistantVMCopy(f, sent, 1, "get", body, name, "取", name)
	}
}

func TestAssistantVMRunFileCheck(t *testing.T) {
	f := vmRouteFlow(t, true)
	const text = "本轮的合成数据 2026"
	sent := assistantVMSent(f, "verify", "主控", text, 1)
	other := assistantVMSent(f, "foreign", "乙方", "另一份文件", 1)
	assistantVMCopy(f, sent, 1, "put", text, assistantVMGuest, "放", assistantVMSource, assistantVMGuest)
	f.send(pcObservation(sent, "rm", assistantVMSource), "pc-rm")
	f.reject(pcObservation(sent, "ls", assistantVMSource))
	file := assistantVMCopy(f, sent, 1, "get", text, assistantVMGuest, "取", assistantVMGuest)["path"].(string)
	checksum := digestFile([]byte(text))
	run := pcObservation(sent, "run", "文件校验", file, checksum)
	f.reject(pcObservation(other, "run", "文件校验", file, checksum))
	f.reject(pcObservation(sent, "run", "文件校验", assistantVMSource, checksum))
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
	f.reject(run)
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task","native"]}`, 200)
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(run)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	done := f.send(run, "completed")
	trace, _ := done["requests"].([]string)
	textResult, _ := done["result"].(string)
	if done["id"] != sent["id"] || done["slot"] != 1 || done["task"] != "文件校验" || len(trace) == 0 || trace[0] != "run" ||
		!strings.Contains(textResult, checksum) || !strings.Contains(textResult, path.Base(file)) {
		t.Fatal("task did not consume the bound guest result", done)
	}
	for _, op := range trace {
		if op != "run" && op != "wait" {
			t.Fatal("retransferred station bytes", done)
		}
	}
	f.reject(run)
	f.send(zoneInput{Op: "assistant", ID: sent["id"].(string), Assistant: &assistantInput{UseResult: true}}, "assistant")
}

func TestAssistantVMRunArchive(t *testing.T) {
	f := vmRouteFlow(t, true)
	const a, b = "first", "second"
	sent := assistantPutTurn(f, "codex", labFile{Name: "a.txt", Data: []byte(a)}, labFile{Name: "b.txt", Data: []byte(b)})
	f.send(pcObservation(sent, "put", nativeInput+"a.txt", nativeInput+"b.txt", "素材/资料/"), "pc-put")
	result := func(name, body string) string {
		t.Helper()
		assistantVMCopy(f, sent, 1, "put", body, name, "放", "素材/资料/"+name, name)
		return assistantVMCopy(f, sent, 1, "get", body, name, "取", name)["path"].(string)
	}
	first := result("a.txt", a)
	second := result("b.txt", b)
	f.send(pcObservation(sent, "rm", "-r", "素材/资料"), "pc-rm")
	run := pcObservation(sent, "run", "ZIP打包", second, first, "--bg")
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
	f.reject(run)
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task","native"]}`, 200)
	submit := f.send(run, "submitted")
	if !slices.Equal(submit["requests"].([]string), []string{"run"}) {
		t.Fatal("guest ZIP re-uploaded files", submit)
	}
	job := submit["job"].(string)
	f.send(pcObservation(sent, "wait", job), "completed")
	assistantPutClaim(f, sent, job, labFile{Name: "b.txt", Data: []byte(b)}, labFile{Name: "a.txt", Data: []byte(a)})
}

func TestAssistantVMRunMixedArchive(t *testing.T) {
	f := vmRouteFlow(t, true)
	const a, b = "first", "second"
	sent := assistantPutTurn(f, "codex", labFile{Name: "a.txt", Data: []byte(a)}, labFile{Name: "b.txt", Data: []byte(b)})
	f.send(pcObservation(sent, "put", nativeInput+"a.txt", nativeInput+"b.txt", "素材/资料/"), "pc-put")
	assistantVMCopy(f, sent, 1, "put", b, assistantVMGuest, "放", "素材/资料/b.txt", assistantVMGuest)
	file := assistantVMCopy(f, sent, 1, "get", b, assistantVMGuest, "取", assistantVMGuest)["path"].(string)
	run := pcObservation(sent, "run", "ZIP打包", "素材/资料/a.txt", file, "--bg")
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
	f.reject(run)
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task","native"]}`, 200)
	submit := f.send(run, "submitted")
	if !slices.Equal(submit["requests"].([]string), []string{"run"}) {
		t.Fatal("mixed ZIP re-uploaded files", submit)
	}
	job := submit["job"].(string)
	f.send(pcObservation(sent, "wait", job), "completed")
	assistantPutClaim(f, sent, job, labFile{Name: "素材/资料/a.txt", Data: []byte(a)}, labFile{Name: file, Data: []byte(b)})
}
