package main

import (
	"bytes"
	"fmt"
	"image"
	"maps"
	"slices"
	"strings"
	"testing"
)

// The WebP and CSV inputs pass through the real, local fixed-task worker.
// Wait until the worker finishes so that explicit waits have one deterministic
// terminal row. The foreground loop can legitimately have more progress rows.
func observedCLIRun(f *collectionFlow, sent row, mode string, args ...string) row {
	f.t.Helper()
	if mode == "run" {
		return f.send(pcObservation(sent, args...), "completed")
	}
	start := f.send(pcObservation(sent, append(args, "--bg")...), "submitted")
	job := start["job"].(string)
	state := start["state"].(string)
	text, _ := start["stdout"].(string)
	if start["exit_code"] != 0 || !strings.HasPrefix(text, job+"  "+args[1]+"  "+pcExecState(state)) ||
		!slices.Equal(start["requests"].([]string), []string{"put", "run"}) {
		f.t.Errorf("background submission lost the terminal line or collected early: %#v", start)
	}
	awaitCancelState(f.t, f.z.slots[start["slot"].(int)], job, "done")
	wait := pcObservation(sent, "wait", job)
	wait.PC.DeferGet = mode == "deferred"
	out := f.send(wait, "completed")
	if out["job"] != job || out["state"] != "done" {
		f.t.Fatal("wait changed job", out)
	}
	if state == "done" && text != "" && text != out["stdout"] {
		f.t.Errorf("already completed --bg receipt changed on wait: %q vs %q", text, out["stdout"])
	}
	return out
}

func observedCLIFile(f *collectionFlow, sent, out row, mode, name, label, detail string) []byte {
	f.t.Helper()
	task := out["task"].(string)
	job := out["job"].(string)
	id := sent["id"].(string)
	path := "成果/" + name
	if out["id"] != id {
		f.t.Fatal("receipt changed the owning turn")
	}
	trace := out["requests"].([]string)
	collected := out
	switch mode {
	case "run":
		if len(trace) < 3 || trace[0] != "put" || trace[1] != "run" || trace[len(trace)-1] != "get" ||
			slices.ContainsFunc(trace[2:len(trace)-1], func(op string) bool { return op != "wait" }) {
			f.t.Fatal("unexpected foreground requests", trace)
		}
	case "wait":
		if !slices.Equal(trace, []string{"wait", "get"}) {
			f.t.Fatal("wrong automatic collection", trace)
		}
	case "deferred":
		if !slices.Equal(trace, []string{"wait"}) || out["path"] != path || out["result"] != path ||
			f.z.turns[id].output != nil || f.z.turns[id].stationAnswer != "" {
			f.t.Fatal("wait consumed the deferred output", out)
		}
		get := pcObservation(sent, "get", path, pcOutDir)
		collected = f.send(get, "pc-get")
		if collected["job"] != job || collected["id"] != id || collected["exit_code"] != 0 || collected["name"] != name ||
			!slices.Equal(collected["requests"].([]string), []string{"get"}) {
			f.t.Fatal("wrong explicit collection", collected)
		}
		f.reject(get)
	}
	last := f.z.history.Events[len(f.z.history.Events)-1]
	if last.Outcome == nil || last.Outcome.Job.File == nil || last.Outcome.Job.File.Name != name {
		f.t.Fatal("missing collected file")
	}
	data := last.Outcome.Job.File.Data
	if len(data) == 0 || len(data) >= 1024 {
		f.t.Fatal("expected a small inline result", len(data))
	}
	if mode == "deferred" && (out["size"] != int64(len(data)) || collected["sha256"] != digestFile(data)) {
		f.t.Fatal("descriptor and file disagree")
	}
	message := ""
	if task == "表格查询" {
		message = "  表格查询完成"
	}
	summary := fmt.Sprintf("%s  %s  已完成%s\n%s：%s\n大小：%d B%s", job, task, message, label, path, len(data), detail)
	stdout, _ := out["stdout"].(string)
	if out["exit_code"] != 0 || !(stdout == summary || mode == "run" && strings.HasSuffix(stdout, "\n"+summary)) {
		f.t.Errorf("got exit=%v stdout=%q, want terminal lines %q", out["exit_code"], stdout, summary)
	}
	answer := fmt.Sprintf("%s已完成，生成 %d 字节的文件。", task, len(data))
	if collected["result"] != answer {
		f.t.Fatal("terminal details leaked into the chat answer", collected["result"])
	}
	f.restart()
	v := f.z.turns[id]
	if len(f.z.slots) != 0 || v == nil || v.stationAnswer != answer || v.output == nil || v.output.Name != name ||
		v.digest != digestFile(data) || v.deferred != nil || v.job != nil {
		f.t.Fatal("replay lost the file or resubmitted the task")
	}
	f.reject(pcObservation(sent, "wait", job))
	f.reject(pcObservation(sent, "get", path, pcOutDir))
	return data
}

func TestObservedCLISingleImage(t *testing.T) {
	_, webp := pcImageFormatSamples(t)
	for _, tc := range []struct {
		task, ext, format string
		args              []string
		width, height     int
	}{
		{"图片裁剪", "png", "png", []string{"1", "0", "2", "1"}, 2, 1},
		{"图片改尺寸", "png", "png", []string{"16"}, 3, 2},
		{"图片转格式", "jpg", "jpeg", []string{"jpg"}, 3, 2},
	} {
		for _, mode := range []string{"run", "wait", "deferred"} {
			t.Run(tc.task+"/"+mode, func(t *testing.T) {
				f := collectionStart(t, false)
				nativeConnection(f, `{"outAuto":true}`, "")
				sent := assistantPutTurn(f, "claude", webp)
				args := append([]string{"run", tc.task, nativeInput + webp.Name}, tc.args...)
				out := observedCLIRun(f, sent, mode, args...)
				name := "image-" + out["job"].(string) + "." + tc.ext
				data := observedCLIFile(f, sent, out, mode, name, "图片", "")
				cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
				if err != nil || cfg.Width != tc.width || cfg.Height != tc.height || format != tc.format {
					t.Fatal("wrong image", cfg, format, err)
				}
				finishGet(f, sent["id"].(string))
				delivered := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
				file, ok := delivered["attachment"].(*labFile)
				if !ok || file.Name != name || !bytes.Equal(file.Data, data) || delivered["to"] != "主控" {
					t.Fatal("the private turn did not receive its original file")
				}
				ack := zoneInput{Op: "ack", ID: delivered["id"].(string)}
				f.send(ack, "ack")
				f.reject(ack)
			})
		}
	}
}

const observedCSVHeader = "列\u00a0名"
const observedCSVCell = "x\u00a0y\u2061z\U000e0010"
const observedCSV = observedCSVHeader + "\n" + observedCSVCell + "\n"

func TestObservedCLIRateRetry(t *testing.T) {
	for _, mode := range []string{"immediate", "deferred"} {
		t.Run(mode, func(t *testing.T) {
			f := collectionStart(t, false)
			_, webp := pcImageFormatSamples(t)
			sent := assistantPutTurn(f, "claude", webp)
			sub := f.send(pcObservation(sent, "run", "图片转格式", nativeInput+webp.Name, "png", "--bg"), "submitted")
			slot := f.z.slots[sub["slot"].(int)]
			id := sub["job"].(string)
			awaitCancelState(t, slot, id, "done")
			wait := pcObservation(sent, "wait", id)
			wait.PC.DeferGet = mode == "deferred"
			fillSlotWindow(t, slot, 0)
			seq := slot.seq
			got := f.send(wait, "completed")
			trace := []string{"wait"}
			if !wait.PC.DeferGet {
				trace = append(trace, "get")
			}
			if slot.seq-seq != uint64(len(trace)+1) || !slices.Equal(got["requests"].([]string), trace) || got["exit_code"] != 0 ||
				!strings.Contains(got["stdout"].(string), "图片：成果/image-"+id+".png") {
				t.Fatalf("expected one pre-forward refusal and one receipt, got %+v (attempts %d)", got, slot.seq-seq)
			}
			f.restart()
		})
	}
}

func TestObservedCLIQueryPreview(t *testing.T) {
	for _, mode := range []string{"run", "wait", "deferred"} {
		t.Run(mode, func(t *testing.T) {
			f := collectionStart(t, false)
			sent := assistantFolderTurn(f, "codex", "演示.csv", observedCSV)
			out := observedCLIRun(f, sent, mode, "run", "表格查询", nativeInput+"演示.csv", "SELECT * FROM 表")
			name := "query-" + out["job"].(string) + ".csv"
			const preview = "\n结果行数：1\n列名：[\"列\\u00a0名\"]\n  \"x\\u00a0y\\u2061z\\udb40\\udc10\""
			data := observedCLIFile(f, sent, out, mode, name, "结果", preview)
			if string(data) != observedCSV {
				t.Fatal("terminal quoting changed the CSV bytes")
			}
		})
	}
}

// Project an actual successful result onto its revision 39 wire shape. The
// original hash is for the old response, even when replayed by a newer build.
func TestObservedCLIV39Replay(t *testing.T) {
	for _, mode := range []string{"image", "query"} {
		t.Run(mode, func(t *testing.T) {
			f := collectionStart(t, false)
			var sent, got row
			if mode == "image" {
				_, webp := pcImageFormatSamples(t)
				sent = assistantPutTurn(f, "claude", webp)
				got = f.send(pcObservation(sent, "run", "图片裁剪", nativeInput+webp.Name, "1", "0", "2", "1"), "completed")
			} else {
				sent = assistantFolderTurn(f, "codex", "旧.csv", observedCSV)
				start := f.send(pcObservation(sent, "run", "表格查询", nativeInput+"旧.csv", "SELECT * FROM 表", "--bg"), "submitted")
				id := start["job"].(string)
				awaitCancelState(t, f.z.slots[start["slot"].(int)], id, "done")
				wait := pcObservation(sent, "wait", id)
				wait.PC.DeferGet = true
				got = f.send(wait, "completed")
			}
			h := f.z.history
			for i := range h.Events {
				h.Events[i].Revision = 39
			}
			n := len(h.Events) - 1
			rec := &h.Events[n]
			job := rec.Outcome.Job
			old := maps.Clone(got)
			if mode == "image" {
				// A foreground single-image run returned only the short reply.
				rec.Outcome.Job = labTask{ID: job.ID, Task: job.Task, State: job.State, Trace: job.Trace, Text: job.Text,
					Status: job.Status, Region: job.Region, File: job.File}
				for _, key := range []string{"stdout", "exit_code", "path", "size", "state"} {
					delete(old, key)
				}
			} else {
				// The historical deferred preview emitted these format marks
				// verbatim. Re-quoting the old row would invalidate its hash.
				if job.WaitInfo == nil || job.WaitInfo.Query == nil || !slices.Equal(job.Trace, []string{"wait"}) {
					t.Fatal("missing query preview")
				}
				rec.Outcome.Job.WaitInfo = &fixedWait{States: []string{"done"}, Query: job.WaitInfo.Query}
				old["stdout"] = fmt.Sprintf("%s  表格查询  已完成\n结果：成果/query-%s.csv\n大小：%d B\n结果行数：1\n列名：[\"%s\"]\n  \"%s\"",
					job.ID, job.ID, len(observedCSV), observedCSVHeader, observedCSVCell)
			}
			rec.Result = rowHash(old)
			if !rec.validOutcome() {
				t.Fatal("old observation was rejected")
			}
			oldBytes := nativeJSON(*rec)
			f.restart()
			id := sent["id"].(string)
			if len(f.z.slots) != 0 || !bytes.Equal(oldBytes, nativeJSON(f.z.history.Events[n])) {
				t.Fatal("changed old receipt on restart")
			}
			if mode == "image" {
				if f.z.turns[id].stationAnswer != old["result"] || f.z.turns[id].digest != digestFile(job.File.Data) {
					t.Fatal("lost old image")
				}
				finishGet(f, id)
			} else {
				state := collectStatus(f, sent)
				if state["has_result"] != false || state["pending_get"] != old["path"] {
					t.Fatal("descriptor promoted to a file", state)
				}
				f.reject(pcObservation(sent, "get", old["path"].(string), pcOutDir))
				f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
			}
			if len(f.z.history.Events) <= n+1 || f.z.history.Events[n+1].Revision != zoneRevision {
				t.Fatal("missing fresh operation")
			}
			f.restart()
			if len(f.z.slots) != 0 || !bytes.Equal(oldBytes, nativeJSON(f.z.history.Events[n])) {
				t.Fatal("mixed replay rewrote old receipt")
			}
		})
	}
}
