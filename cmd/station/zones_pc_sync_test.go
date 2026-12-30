package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"wscompute/vmproto"
)

const syncInput = "data/transfer/in"

func TestAssistantSyncBoundaries(t *testing.T) {
	for _, size := range []int{1, vmproto.MaxSyncInline, vmproto.MaxSyncInline + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			f := vmRouteFlow(t, true)
			nativeConnection(f, `{"outAuto":false}`, "")
			body := strings.Repeat("x", size)
			sent := assistantVMSent(f, "sized", "主控", body, 0)
			q := pcObservation(sent, "sync", syncInput)
			res := f.send(q, "pc-sync")
			trace := res["requests"].([]string)
			if res["bytes"] != int64(size) || res["needs"] != 1 || slices.Contains(trace, "sync.put") != (size > vmproto.MaxSyncInline) ||
				slices.Contains(trace, "chunk") != (size > vmproto.MaxSyncInline) {
				t.Fatal(res)
			}
			if again := f.send(q, "pc-sync"); again["needs"] != 0 || again["bytes"] != int64(0) {
				t.Fatal(again)
			}
			assistantVMCommand(f, sent, 1, "pc-ls", "ls")
			got := assistantVMCommand(f, sent, 1, "pc-vm-get", "vm", "取", "项目/in/同名.txt")
			name := assistantVMFetch(f, sent, 1, got["path"].(string), body, "")
			assistantVMClaim(f, sent, "主控", name, body)
		})
	}
}

func TestAssistantSyncBackupReadOnly(t *testing.T) {
	f := vmRouteFlow(t, true)
	const before = "original"
	const edit = "modified"
	sent := assistantPutTurn(f, "codex", labFile{Name: "a.txt", Data: []byte(before)}, labFile{Name: "b.txt", Data: []byte(edit)})
	q := pcObservation(sent, "sync", syncInput)
	f.send(q, "pc-sync")
	assistantVMCommand(f, sent, 1, "pc-put", "put", nativeInput+"b.txt", assistantVMSource)
	assistantVMCommand(f, sent, 1, "pc-vm-put", "vm", "放", "--yes", assistantVMSource, "项目/in/a.txt")
	preview := assistantVMCommand(f, sent, 1, "pc-sync", "sync", "--带git", "--试运行", "--", "./"+syncInput+"/")
	if preview["backup_dir"] != nil || !slices.Equal(preview["backups"].([]string), []string{"a.txt"}) {
		t.Fatal(preview)
	}
	r := f.send(q, "pc-sync")
	backup := r["backup_dir"].(string) + "/a.txt"
	assistantVMCommand(f, sent, 1, "pc-vm-stop", "vm", "stop")
	f.reject(pcObservation(sent, "vm", "放", "--yes", assistantVMSource, backup))
	f.reject(pcObservation(sent, "vm", "取", r["backup_dir"].(string)+"/b.txt"))
	f.reject(pcObservation(sent, "vm", "取", pcBackupPrefix+"unknown/a.txt"))
	f.reject(pcObservation(sent, "vm", "取", r["backup_dir"].(string)+"/../a.txt"))
	fresh := assistantVMCommand(f, sent, 1, "pc-vm-get", "vm", "取", "项目/in/a.txt")
	saved := assistantVMCommand(f, sent, 1, "pc-vm-get", "vm", "取", backup)
	if saved["path"] == fresh["path"] || saved["renamed"] != true {
		t.Fatal(saved)
	}
	file := assistantVMFetch(f, sent, 1, saved["path"].(string), edit, "改动.txt")
	if file != "改动.txt" {
		t.Fatal(file)
	}
}

func TestAssistantSyncRefusals(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		f := vmRouteFlow(t, enabled)
		sent := assistantVMSent(f, "invalid", "主控", "test", 0)
		f.reject(zoneInput{Op: "pc-sync", ID: sent["id"].(string), Params: []string{syncInput}})
		for _, args := range [][]string{{}, {"--带git"}, {syncInput, syncInput}, {"--", "--试运行", syncInput}, {"--json", syncInput}, {"/" + syncInput}, {"../" + syncInput}, {"."}, {".ssh"}, {nativeInput + "同名.txt"}, {"data/transfer/out"}} {
			f.reject(pcObservation(sent, append([]string{"sync"}, args...)...))
		}
		q := pcObservation(sent, "sync", syncInput)
		if enabled {
			f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
		}
		f.reject(q)
		if len(f.z.slots) != 0 {
			t.Fatal("invalid command started a worker")
		}
	}
}

func TestPCSyncRetry(t *testing.T) {
	s, err := openSlotWithVM("")
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	task := new(labTask)
	if _, err = s.ensureCopyGuest(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	src, err := pcSyncFiles([]labFile{{Name: "a.txt", Data: []byte("test")}}, false)
	if err != nil {
		t.Fatal(err)
	}
	s.unfinished = &pcSyncSession{"demo", strings.Repeat("a", 32)}
	v, err := s.sendPCProject(t.Context(), task, "demo", src, true)
	if err != nil || !slices.Equal(v.ops, []string{"abort", "begin", "manifest", "plan", "abort"}) || s.unfinished != nil {
		t.Fatal(v, err)
	}
	src.data[src.entries[0].Hash][0] = 'T'
	if _, err = s.sendPCProject(t.Context(), task, "demo", src, false); err == nil || s.unfinished != nil {
		t.Fatal("changed file was accepted or session leaked")
	}
	src.data[src.entries[0].Hash][0] = 't'
	if _, err = s.sendPCProject(t.Context(), task, "demo", src, false); err != nil {
		t.Fatal(err)
	}
	// WeChat rejects empty attachments. The underlying workspace protocol
	// still has to commit a final, zero-length blob for an empty file.
	empty := digestFile(nil)
	src = pcSyncSource{entries: []vmproto.ProjectSyncEntry{{Path: "empty.txt", Kind: "file", Hash: empty}}, data: map[string][]byte{empty: {}}}
	v, err = s.sendPCProject(t.Context(), task, "demo", src, false)
	if err != nil || v.bytes != 0 || len(v.needs) != 1 || !slices.Equal(v.deletes, []string{"a.txt"}) {
		t.Fatal(v, err)
	}
}

func TestPCSyncPlanValidation(t *testing.T) {
	src, err := pcSyncFiles([]labFile{{Name: "a.txt", Data: []byte("test")}}, false)
	if err != nil {
		t.Fatal(err)
	}
	need := vmproto.ProjectSyncItem{Kind: "need", Value: src.entries[0].Hash}
	backup := vmproto.ProjectSyncItem{Kind: "backup", Value: "文档/a.txt"}
	del := vmproto.ProjectSyncItem{Kind: "delete", Value: "文档/b.txt"}
	for _, page := range []vmproto.ProjectSyncResult{
		{}, {Next: 2, Items: []vmproto.ProjectSyncItem{need}}, {Next: 1, Items: []vmproto.ProjectSyncItem{{Kind: "need", Value: "missing"}}},
		{Next: 2, Items: []vmproto.ProjectSyncItem{need, need}}, {Next: 2, Items: []vmproto.ProjectSyncItem{backup, backup}},
		{Next: 1, Items: []vmproto.ProjectSyncItem{{Kind: "delete", Value: "../x"}}},
		{Next: 1, Items: []vmproto.ProjectSyncItem{{Kind: "backup", Value: ".ssh/config"}}},
		{Next: 1, Items: []vmproto.ProjectSyncItem{{Kind: "unknown", Value: "x"}}},
		{Next: 25, Items: make([]vmproto.ProjectSyncItem, 25)},
	} {
		page.Done = len(page.Items) > 0
		if err := new(pcSyncResult).plan(src, func(q vmproto.ProjectSyncRequest) (vmproto.ProjectSyncResult, error) { return page, nil }); err == nil {
			t.Fatal(page)
		}
	}
	var v pcSyncResult
	err = v.plan(src, func(q vmproto.ProjectSyncRequest) (vmproto.ProjectSyncResult, error) {
		if q.Op != "plan" {
			t.Fatal(q)
		}
		if q.Offset == 0 {
			return vmproto.ProjectSyncResult{Next: 1, Items: []vmproto.ProjectSyncItem{need}}, nil
		}
		if q.Offset != 1 {
			t.Fatal(q)
		}
		return vmproto.ProjectSyncResult{Next: 3, Items: []vmproto.ProjectSyncItem{backup, del}, Done: true}, nil
	})
	if err != nil || v.bytes != 4 || !slices.Equal(v.backups, []string{backup.Value}) || !slices.Equal(v.deletes, []string{del.Value}) {
		t.Fatal(v, err)
	}
}

func TestAssistantSyncUntrackedVMFiles(t *testing.T) {
	f := vmRouteFlow(t, true)
	sent := assistantVMSent(f, "mixed", "主控", "current", 1)
	put := func(name string) {
		assistantVMCommand(f, sent, 1, "pc-vm-put", "vm", "放", assistantVMSource, "项目/in/"+name)
	}
	put("临时.txt")
	q := pcObservation(sent, "sync", syncInput)
	if got := f.send(q, "pc-sync"); got["needs"] != 1 {
		t.Fatal(got)
	}
	put("More.txt")
	f.reject(pcObservation(sent, "vm", "放", assistantVMSource, "项目/in/more.txt"))
	if got := f.send(q, "pc-sync"); got["needs"] != 0 || len(got["deletes"].([]string)) != 0 {
		t.Fatal(got)
	}
	for _, name := range []string{"临时.txt", "More.txt", "同名.txt"} {
		assistantVMCommand(f, sent, 1, "pc-vm-get", "vm", "取", "项目/in/"+name)
	}
}
