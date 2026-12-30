package main

import (
	"encoding/json"
	"strings"
	"testing"

	"wscompute/station"
)

func imageFolderResults(f *collectionFlow, sent row, jobs ...row) int64 {
	f.t.Helper()
	var total int64
	want := map[string]int64{}
	for _, j := range jobs {
		size := int64(j["size"].(int))
		want[j["name"].(string)] = size
		total += size
	}
	for _, e := range assistantFolderLS(f, sent, 1, "成果", true, len(jobs)) {
		if e.Dir || e.Size <= 0 || want[e.Name] != e.Size {
			f.t.Fatal("unexpected image", e, want)
		}
		delete(want, e.Name)
	}
	assistantFolderDU(f, sent, "成果", int64(len(jobs)), 0, total)
	return total
}

func TestZoneImageBatchFolderForeground(t *testing.T) {
	f, sent := imageBatchTurn(t)
	files := f.z.turns[sent["id"].(string)].inputs
	inputBytes := int64(len(files[0].Data) + len(files[1].Data))
	run := pcObservation(sent, "run", "图片批量", "转格式", "jpg", firstPNG, secondPNG)
	jobs := f.send(run, "completed")["jobs"].([]row)
	outBytes := imageFolderResults(f, sent, jobs...)
	assistantFolderDU(f, sent, "", 4, 4, inputBytes+outBytes)
	assistantFolderDU(f, sent, "素材", 2, 2, inputBytes)
	dirs := assistantFolderLS(f, sent, 1, "素材", true, 2)
	for _, d := range dirs {
		if !d.Dir || !strings.HasPrefix(d.Name, "批次-") {
			t.Fatal(d)
		}
		dir := "素材/" + d.Name
		entry := assistantFolderLS(f, sent, 1, dir, true, 1)[0]
		assistantFolderDU(f, sent, dir, 1, 0, entry.Size)
	}
	// A second assistant uses the same slot and successfully collects only
	// the first of its two images. Neither sees the other's data.
	other := assistantPutTurn(f, "codex", labFile{Name: "c.png", Data: files[0].Data}, labFile{Name: "d.png", Data: files[1].Data})
	partial := f.send(pcObservation(other, "run", "图片批量", "裁剪", "0", "0", "20", "11", nativeInput+"c.png", nativeInput+"d.png"), "failed")["jobs"].([]row)
	imageFolderResults(f, other, partial[0])
	imageFolderResults(f, sent, jobs...)
	f.reject(pcObservation(other, "du", "素材/"+dirs[0].Name))
	f.reject(pcObservation(other, "ls", "成果/"+jobs[0]["name"].(string)))
	f.reject(pcObservation(sent, "du", "成果/"+partial[0]["name"].(string)))
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	assistantFolderLS(f, sent, 2, "", true, 0)
	f.reject(pcObservation(sent, "--站", "2", "du", "成果"))
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(pcObservation(sent, "ls", "成果"))
}

func TestZoneImageBatchFolderStaged(t *testing.T) {
	f, sent := imageBatchTurn(t)
	dir := "素材/图片"
	put := f.send(pcObservation(sent, "put", firstPNG, secondPNG, dir+"/"), "pc-put")
	sizes := put["sizes"].([]int64)
	inputBytes := sizes[0] + sizes[1]
	prefix := f.z.slots[1].pcStageFor(sent["id"].(string)).prefix
	jobs := f.send(pcObservation(sent, "run", "图片批量", "转格式", "jpg", dir+"/a.png", dir+"/b.png", "--bg"), "submitted")["jobs"].([]row)
	a, b := jobs[0]["job"].(string), jobs[1]["job"].(string)
	assistantFolderDU(f, sent, "", 2, 2, inputBytes)
	f.reject(pcObservation(sent, "ls", "成果"))
	second := f.send(pcObservation(sent, "wait", b), "completed")
	imageFolderResults(f, sent, second)
	f.reject(pcObservation(sent, "du", "成果/image-"+a+".jpg"))
	first := f.send(pcObservation(sent, "wait", a), "completed")
	outputBytes := imageFolderResults(f, sent, first, second)
	assistantFolderDU(f, sent, "", 4, 3, inputBytes+outputBytes)
	assistantFolderLS(f, sent, 1, "", true, 2)
	if d := assistantFolderLS(f, sent, 1, "素材", true, 1)[0]; d.Name != "图片" || !d.Dir {
		t.Fatal(d)
	}
	assistantFolderLS(f, sent, 1, dir, true, 2)
	f.reject(pcObservation(sent, "ls", prefix+dir))
	f.restart()
	assistantFolderLS(f, sent, 1, "", true, 0)
}

func TestZoneImageBatchFolderMixed(t *testing.T) {
	f, sent := imageBatchTurn(t)
	files := f.z.turns[sent["id"].(string)].inputs
	inputBytes := int64(len(files[0].Data) + len(files[1].Data))
	f.send(pcObservation(sent, "put", firstPNG, "素材/暂存/a.png"), "pc-put")
	prefix := f.z.slots[1].pcStageFor(sent["id"].(string)).prefix
	jobs := f.send(pcObservation(sent, "run", "图片批量", "转格式", "png", "素材/暂存/a.png", secondPNG), "completed")["jobs"].([]row)
	outputBytes := imageFolderResults(f, sent, jobs...)
	assistantFolderDU(f, sent, "", 4, 4, inputBytes+outputBytes)
	assistantFolderDU(f, sent, "素材", 2, 2, inputBytes)
	assistantFolderLS(f, sent, 1, "", true, 2)
	dirs := assistantFolderLS(f, sent, 1, "素材", true, 2)
	if !strings.HasPrefix(dirs[0].Name, "批次-") || "素材/"+dirs[0].Name+"/" == prefix || dirs[1].Name != "暂存" {
		t.Fatal(dirs)
	}
	f.reject(pcObservation(sent, "du", prefix))
	assistantFolderLS(f, sent, 1, "素材/暂存/a.png", false, 1)
	assistantFolderLS(f, sent, 1, "素材/"+dirs[0].Name+"/b.png", false, 1)
}

func TestZoneImageBatchFolderWorkspaceRestart(t *testing.T) {
	f, source := imageBatchTurn(t)
	p := newTestSupervisor(t, false)
	step := func(q zoneInput, action string) row {
		t.Helper()
		return supervisedStep(t, p, q, action)
	}
	for _, file := range f.z.turns[source["id"].(string)].inputs {
		step(inboundMsg("image-"+file.Name, file.Name, string(file.Data), 0), "buffer")
	}
	step(dispatchMsg("caption", "@claude 处理图片"), "buffer")
	flush := step(zoneInput{Op: "advance", Seconds: 4}, "flushed")
	id := flush["items"].([]any)[0].(map[string]any)["id"].(string)
	sent := step(assistCommand(id, ""), "assistant")
	step(pcObservation(sent, "put", firstPNG, secondPNG, "素材/"), "pc-put")
	items := step(pcObservation(sent, "run", "图片批量", "转格式", "png", "素材/a.png", "素材/b.png", "--bg"), "submitted")["jobs"].([]any)
	for n := 2; n >= 0; n-- {
		info := step(zoneInput{Op: "restart-workspace"}, "restarted")
		if info["jobs"] != float64(n) || info["stations"] != float64(1) {
			t.Fatal(n, info)
		}
		var u station.DuReply
		raw := step(pcObservation(sent, "du", "--json"), "pc-du")["stdout"].(string)
		if json.Unmarshal([]byte(raw), &u) != nil || u.Files != int64(4-n) {
			t.Fatal(n, raw)
		}
		if n != 0 {
			step(pcObservation(sent, "wait", items[n-1].(map[string]any)["job"].(string)), "completed")
		}
	}
}
