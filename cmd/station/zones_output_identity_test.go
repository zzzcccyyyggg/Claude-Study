package main

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"wscompute/station"
)

// This simulates the two-minute foreground window without running a media
// tool or sleeping. Full trace counts and distinct step text must survive.
func TestFixedOutputRepeatedProgress(t *testing.T) {
	const id = "abcdefghij-abcdefghij-abcd"
	file := station.OutputFile{Path: "成果/convert-" + id + ".mp4", Bytes: 1}
	p := taskProgress{State: "running", Step: "处理中"}
	r := &taskReceipt{Output: &file}
	j := labTask{ID: id, Task: "视频转码", State: "done", Text: "视频转码已完成，生成 1 字节的文件。",
		File: &labFile{Name: "convert-" + id + ".mp4", Data: []byte{1}}, Receipt: r}
	for i := range 4800 {
		if i == 900 {
			p.Step = "写入"
		}
		if i == 2400 {
			p.Message = "正在写入"
		}
		r.Progress = mergeProgress(r.Progress, []taskProgress{p})
		j.Trace = append(j.Trace, "wait")
	}
	r.Progress = mergeProgress(r.Progress, []taskProgress{{State: "done"}})
	j.Trace = append(j.Trace, "wait")
	w := &fixedWait{Progress: r.Progress}
	deferred := labTask{ID: j.ID, Task: j.Task, State: j.State, Trace: j.Trace, WaitInfo: w, Deferred: &file, Text: file.Path}
	j.Trace = append(j.Trace, "get")
	got := row{}
	if len(r.Progress) != 4 || len(nativeJSON(r)) > 1024 || !j.taskOutput(got, false) || !w.validStates(deferred) ||
		got["stdout"] != w.stdout(deferred) || strings.Count(got["stdout"].(string), "运行中") != 3 ||
		!strings.Contains(got["stdout"].(string), "运行中  写入  正在写入") || got["exit_code"] != 0 {
		t.Fatalf("lost observation or file: %d %v", len(r.Progress), got)
	}
	for _, value := range []int{-1, 0, 898, 900, math.MaxInt} {
		r.Progress[0].Repeat = value
		if j.taskOutput(nil, false) || w.validStates(deferred) {
			t.Fatalf("invalid repeat %d", value)
		}
	}
	r.Progress[0].Repeat = 899
	r.Progress[2].Repeat--
	r.Progress[3].Repeat++
	if j.taskOutput(nil, false) || w.validStates(deferred) {
		t.Fatal("terminal state repeated")
	}
}

// Exercise the ordinary collection and explicit wait routes with the same
// reply. In particular a failed get is not a sufficient rejection: there
// must have been no request, grant, capacity charge or saved result.
func TestFixedOutputIdentity(t *testing.T) {
	out := func(name string, size int64) *station.OutputFile {
		return &station.OutputFile{Path: "成果/" + name, Bytes: size}
	}
	frame := func(name string, width int) *station.VideoFrame {
		return &station.VideoFrame{Path: "成果/" + name, Width: width, Height: 4096}
	}
	query := &station.CSVQuery{Columns: []string{"编号"}, Preview: [][]*string{}}
	packed := out("packed-end.zip", 9)
	for _, c := range []struct {
		key, kind string
		result    station.TaskResult
	}{
		{"other-id", "ZIP打包", station.TaskResult{Output: out("packed-other-end.zip", 9)}},
		{"wrong-prefix", "ZIP打包", station.TaskResult{Output: out("wrong-end.zip", 9)}},
		{"wrong-extension", "ZIP打包", station.TaskResult{Output: out("packed-end.7z", 9)}},
		{"empty", "ZIP打包", station.TaskResult{Output: out("packed-end.zip", 0)}},
		{"before-budget", "ZIP打包", station.TaskResult{Output: out("packed-old-end.zip", station.InlineBytes+1)}},
		{"not-an-image", "图片改尺寸", station.TaskResult{Output: out("image-end.bmp", 9)}},
		{"frame-as-file", "ZIP打包", station.TaskResult{Frame: frame("packed-end.zip", 1)}},
		{"frame-no-dimensions", "视频抽帧", station.TaskResult{Output: out("frame-end.png", 9)}},
		{"frame-empty", "视频抽帧", station.TaskResult{Frame: frame("frame-end.png", 0)}},
		{"frame-area", "视频抽帧", station.TaskResult{Frame: frame("frame-end.png", 4097)}},
		{"frame-wrong-name", "视频抽帧", station.TaskResult{Frame: frame("frame-other-end.png", 1)}},
		{"frame-conflict", "视频抽帧", station.TaskResult{Frame: frame("frame-end.png", 1), Output: out("frame-b-end.png", 9)}},
		{"loudness-missing", "响度统一", station.TaskResult{Output: out("loudness-end.m4a", 9)}},
		{"loudness-range", "响度统一", station.TaskResult{Output: out("loudness-end.mp4", 9), Loudness: &station.LoudnessResult{InputLUFS: -201}}},
		{"query-missing-preview", "表格查询", station.TaskResult{Output: out("query-end.csv", 9)}},
		{"query-missing-file", "表格查询", station.TaskResult{Query: query}},
		{"query-invalid", "表格查询", station.TaskResult{Output: out("query-end.csv", 9), Query: &station.CSVQuery{}}},
		{"extra-query", "ZIP打包", station.TaskResult{Output: packed, Query: query}},
		{"extra-video", "ZIP打包", station.TaskResult{Output: packed, Video: &station.VideoInfo{}}},
		{"extra-archive", "ZIP打包", station.TaskResult{Output: packed, Unpacked: &station.UnpackedArchive{}}},
		{"extra-table", "ZIP打包", station.TaskResult{Output: packed, CSV: &station.CSVOverview{}}},
		{"extra-script", "ZIP打包", station.TaskResult{Output: packed, Script: &station.ScriptResult{}}},
		{"wrong-result", "自检", station.TaskResult{Output: packed}},
		{"wrong-overview", "自检", station.TaskResult{CSV: &station.CSVOverview{Columns: []string{"a"}}}},
		{"wrong-video", "工具自检", station.TaskResult{Video: &station.VideoInfo{Codec: "a", Width: 1, Height: 1}}},
		{"invalid-video", "视频信息", station.TaskResult{Video: &station.VideoInfo{Width: 1, Height: 1}}},
		{"unpack-files", "ZIP解包", station.TaskResult{Unpacked: &station.UnpackedArchive{Path: "成果/unpacked-end", Files: 2049}}},
		{"unpack-size", "ZIP解包", station.TaskResult{Unpacked: &station.UnpackedArchive{Path: "成果/unpacked-end", Bytes: 1<<30 + 1}}},
	} {
		for _, mode := range []string{"immediate", "deferred"} {
			t.Run(mode+"/"+c.key, func(t *testing.T) {
				s := newSlot()
				s.recordFolder("end", &uploadAttempt{request: "one"}, nil)
				ctx := context.WithValue(t.Context(), stationResultBudget{}, int64(station.InlineBytes))
				ctx = context.WithValue(ctx, deferFixedGet{}, mode == "deferred")
				task := labTask{ID: "end", Task: c.kind, State: "done"}
				job := station.JobInfo{ID: task.ID, Task: task.Task, State: task.State, TaskResult: c.result}
				got, err := s.collectFixed(ctx, task, job, slotJobCheck{task: c.kind})
				grant := s.folders[0]
				if grant.tree != "" || grant.results != nil || grant.fixedTask != "" || err == nil || errors.Is(err, errHistoryCapacity) || s.seq != 0 || len(got.Trace) != 0 || got.File != nil || got.Deferred != nil || got.WaitInfo != nil || got.ResultTooLarge || got.Text != "" {
					t.Fatalf("invalid %s reached collection: seq=%d got=%+v err=%v", c.kind, s.seq, got, err)
				}
			})
		}
	}
}
