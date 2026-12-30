package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

func importedHandoff(f *collectionFlow) row {
	f.t.Helper()
	f.restart()
	items := f.send(zoneInput{Op: "assistant-status", Mode: "collect"}, "assistant-status")["items"].([]row)
	if len(items) != 1 || items[0]["next"] != "wait" || items[0]["can_compute"] != false || items[0]["has_result"] != true || items[0]["origin"] == nil {
		f.t.Fatal("expected one waiting result", items)
	}
	sent := items[0]
	v := f.z.turns[sent["id"].(string)]
	if len(f.z.slots) > 0 || v.stationJobID != "" || v.job != nil || v.upload != nil || len(v.inputs) > 0 || len(f.z.offers) > 0 || len(f.z.jobOwners) > 0 {
		f.t.Fatal("restored an active task or an announced file")
	}
	f.reject(pcObservation(sent, "run", "自检"))
	if len(f.z.dispatch.notes) > 0 {
		ack := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
		if ack["kind"] != "ack" || ack["to"] != "主控" {
			f.t.Fatal(ack)
		}
		f.send(zoneInput{Op: "ack", ID: ack["id"].(string)}, "ack")
	}
	f.reject(zoneInput{Op: "dispatch-peek"})
	return sent
}

func TestNativeHandoffText(t *testing.T) {
	for _, task := range []string{"文件校验", "表格概览", "自检"} {
		t.Run(task, func(t *testing.T) {
			f := collectionStart(t, false)
			nativeConnection(f, `{"outAuto":false}`, "")
			var sent row
			args := []string{"run", task}
			if task == "自检" {
				f.send(assistMessage("check", "@codex 自检"), "forward")
				sent = tickSent(f)
			} else {
				sent = assistantFolderTurn(f, "codex", "表.csv", "a,b\n2,3\n")
				args = append(args, nativeInput+"表.csv")
			}
			summary := f.send(pcObservation(sent, args...), "completed")["result"].(string)
			tree := turnsSnapshot(f)
			for k := range tree {
				if strings.HasPrefix(k, nativeOutputRoot) {
					t.Fatal("text result generated a file")
				}
			}
			g := nativeStoreFlow(t, nativeFresh(t, tree))
			fresh := importedHandoff(g)
			id := fresh["id"].(string)
			if v := g.z.turns[id]; v.output != nil || v.stationAnswer != summary || v.stationTask != task {
				t.Fatal("wrong receipt", task)
			}
			finishGet(g, id)
			reply := g.send(zoneInput{Op: "dispatch-peek"}, "outbox")
			if reply["to"] != "主控" || reply["attachment"] != nil || !slices.Contains(reply["parts"].([]string), "[codex] "+summary) {
				t.Fatal(reply)
			}
			g.send(zoneInput{Op: "ack", ID: reply["id"].(string)}, "ack")
			g.restart()
			g.reject(zoneInput{Op: "dispatch-peek"})
		})
	}
}

func TestNativeHandoffPartialSelection(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"outAuto":true}`, "")
	sent, paths := multiGetSource(f, "claude", []string{"目录/甲.txt", "忽略.txt", "乙.txt"}, []string{"A", "B", "C"})
	if _, err := f.z.nativeSnapshot(); err == nil {
		t.Fatal("uncollected directory became a completed download")
	}
	f.send(multiGetInput(sent, paths[2], paths[0]), "pc-get")
	g := hostCycle(t, f, false)
	first := importedHandoff(g)
	g.reject(multiGetInput(first, paths[1]))
	tree := turnsSnapshot(g)
	if _, ok := tree[nativeOutputRoot+"忽略.txt"]; ok {
		t.Fatal("unselected member migrated")
	}
	h := nativeStoreFlow(t, nativeFresh(t, tree))
	fresh := importedHandoff(h)
	if fresh["origin"] == first["origin"] {
		t.Fatal("reused origin")
	}
	h.reject(multiGetInput(fresh, paths[1]))
	finishGet(h, fresh["id"].(string))
	for i, name := range []string{"乙.txt", "甲.txt"} {
		h.restart()
		out := h.send(zoneInput{Op: "dispatch-peek"}, []string{"outbox", "notice"}[i])
		file := out["attachment"].(*labFile)
		if out["to"] != "主控" || file.Name != name || string(file.Data) != []string{"C", "A"}[i] {
			t.Fatal("changed result", name)
		}
		h.send(zoneInput{Op: "ack", ID: out["id"].(string)}, "ack")
	}
	h.restart()
	h.reject(zoneInput{Op: "dispatch-peek"})
}

func TestNativeHandoffImageSelection(t *testing.T) {
	f, sent := imageBatchTurn(t)
	jobs := f.send(pcObservation(sent, "run", "图片批量", "转格式", "jpg", firstPNG, secondPNG), "completed")["jobs"].([]row)
	if len(jobs) != 2 {
		t.Fatal(jobs)
	}
	tree := turnsSnapshot(f)
	g := hostCycle(t, f, false)
	fresh := importedHandoff(g)
	id := fresh["id"].(string)
	v := g.z.turns[id]
	if len(v.members) != 2 || v.images != nil {
		t.Fatal("recreated batch jobs")
	}
	members := slices.Clone(v.members)
	finishGet(g, id)
	for i, member := range members {
		r := g.send(zoneInput{Op: "dispatch-peek"}, []string{"outbox", "notice"}[i])
		file := r["attachment"].(*labFile)
		if d := r["file"].(wxbridge.FileDecision); d.Name != member.item.Name || d.Name != file.Name || len(file.Data) == 0 || !bytes.Equal(file.Data, tree[nativeOutputRoot+file.Name]) {
			t.Fatal("image mismatch")
		}
		g.send(zoneInput{Op: "ack", ID: r["id"].(string)}, "ack")
	}
	g.reject(zoneInput{Op: "dispatch-peek"})
}
