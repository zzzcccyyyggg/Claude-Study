package main

import (
	"math"
	"strings"
	"testing"

	"wscompute/station"
)

func TestDeferredQueryAndReplay(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"outAuto":true}`, "")
	sent := assistantFolderTurn(f, "codex", "table.csv", "value\n2\n")
	j := f.send(pcObservation(sent, "run", "表格查询", nativeInput+"table.csv", "SELECT * FROM 表", "--bg"), "submitted")["job"].(string)
	wait := pcObservation(sent, "wait", j)
	wait.PC.DeferGet = true
	done := f.send(wait, "completed")
	path := "成果/query-" + j + ".csv"
	if done["path"] != path || done["exit_code"] != 0 || !strings.HasSuffix(done["stdout"].(string), "结果行数：1\n列名：[\"value\"]\n  \"2\"") {
		t.Fatal(done)
	}
	id := sent["id"].(string)
	if f.z.turns[id].output != nil {
		t.Fatal("premature CSV publication")
	}
	got := f.send(pcObservation(sent, "get", path, pcOutDir+"核对.csv"), "pc-get")
	f.restart()
	if got["sha256"] != f.z.turns[id].digest || len(f.z.slots) != 0 {
		t.Fatal("replay changed CSV")
	}
	tree := turnsSnapshot(f)
	if !strings.Contains(string(tree[nativeOutputRoot+"核对.csv"]), "value") {
		t.Fatal("missing renamed CSV")
	}
}

func TestDeferredWaitSummary(t *testing.T) {
	for _, example := range pcTaskExamples {
		task, _, _ := strings.Cut(example, " ")
		if fixedFileTask(task) != (outputLabel(task) != "") {
			t.Fatal("missing output label", task)
		}
	}
	w := &fixedWait{States: []string{"queued", "running", "running", "done"}}
	j := labTask{ID: "job-06", Task: "ZIP打包", Trace: []string{"wait", "wait", "wait", "wait"}, Deferred: &station.OutputFile{Path: "成果/packed-job-06.zip", Bytes: 42}}
	if !w.valid(j) || !w.validStates(j) || w.stdout(j) != "job-06  ZIP打包  排队中\njob-06  ZIP打包  运行中\njob-06  ZIP打包  已完成\nZIP：成果/packed-job-06.zip\n大小：42 B" {
		t.Fatal(w.stdout(j))
	}
	w.States[1] = "done"
	if w.validStates(j) {
		t.Fatal("accepted duplicate completion")
	}
	j.Task = "响度统一"
	j.Deferred.Path = "成果/loudness-job-06.m4a"
	w.Loudness = &station.LoudnessResult{InputLUFS: -20, OutputLUFS: -14, InputDBTP: -7, OutputDBTP: -1}
	if !w.valid(j) || !strings.HasSuffix(w.stdout(j), "整段响度：-20.00 → -14.00 LUFS\n真峰值：-7.00 → -1.00 dBTP") {
		t.Fatal(w.stdout(j))
	}
	w.Loudness.InputLUFS = math.NaN()
	if w.valid(j) {
		t.Fatal("NaN loudness accepted")
	}
	j.Task = "视频抽帧"
	j.Deferred = &station.OutputFile{Path: "成果/frame-job-06.png", Bytes: -1}
	w.Loudness = nil
	w.Frame = &station.VideoFrame{Path: j.Deferred.Path, Width: 32, Height: 16}
	if !w.valid(j) || !strings.HasSuffix(w.stdout(j), "图片：成果/frame-job-06.png\n分辨率：32 × 16") {
		t.Fatal(w.stdout(j))
	}
}
