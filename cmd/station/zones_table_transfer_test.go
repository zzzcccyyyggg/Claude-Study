package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"wscompute/gate"
	"wscompute/station"
)

func TestTableTransferLimit(t *testing.T) {
	for _, mode := range []string{"run", "wait", "deferred"} {
		t.Run(mode, func(t *testing.T) {
			// A repeated join key makes >20 MiB of legitimate CSV from
			// two small, inline attachments in the built-in query worker.
			const marker = "synthetic-preview-"
			const n = 40 * 540
			const size = int64(len("label\n") + n*1025)
			f := deferredFlow(t)
			cell := marker + strings.Repeat("z", 1024-len(marker))
			f.send(inboundMsg("data", "data.csv", "k,label\n"+strings.Repeat("x,"+cell+"\n", 40), 0), "buffer")
			f.send(inboundMsg("keys", "keys.csv", "k\n"+strings.Repeat("x\n", 540), 0), "buffer")
			f.send(dispatchMsg("caption", "@claude 核对表格"), "buffer")
			f.inFlush(4)
			sent := tickSent(f)
			id := sent["id"].(string)
			args := []string{"--站", "2", "run", "表格查询", nativeInput + "data.csv", nativeInput + "keys.csv", "SELECT label FROM 表1 JOIN 表2 USING (k)"}
			retry := pcObservation(sent, args...)
			q := retry
			var trace []string
			if mode != "run" {
				start := f.send(pcObservation(sent, append(args, "--bg")...), "submitted")
				trace = slices.Clone(start["requests"].([]string))
				q = pcObservation(sent, "wait", start["job"].(string))
				q.PC.DeferGet = mode == "deferred"
			}
			r := f.send(q, "completed")
			job := r["job"].(string)
			path := "成果/query-" + job + ".csv"
			trace = append(trace, r["requests"].([]string)...)
			if len(trace) < 3 || !slices.Equal(trace[:3], []string{"put", "put", "run"}) || slices.ContainsFunc(trace[3:], func(s string) bool { return s != "wait" }) {
				t.Fatal("download or repeated task", trace)
			}
			text, _ := r["stdout"].(string)
			want := fmt.Sprintf(limitedTableFormat("表格查询"), size)
			if r["reason"] != "result-transfer-limit" || r["state"] != "done" || r["exit_code"] != 0 || r["slot"] != 2 ||
				r["size"] != size || r["path"] != path || r["result"] != want || r["attachment"] != nil || r["sha256"] != nil ||
				!strings.Contains(text, path) || !strings.Contains(text, marker) || !strings.Contains(text, "结果行数：21600") {
				t.Fatal("wrong transfer-limit receipt", r)
			}
			last := f.z.history.Events[len(f.z.history.Events)-1]
			if !last.validOutcome() || last.Outcome.Failed || last.Outcome.Job.File != nil || last.Outcome.Job.Receipt == nil ||
				!last.Outcome.Job.Receipt.TransferLimited || len(nativeJSON(last)) > station.InlineBytes {
				t.Fatal("oversized or malformed history")
			}
			status := collectStatus(f, sent)
			if status["has_result"] != true || status["can_compute"] != false || status["pending_get"] != nil {
				t.Fatal(status)
			}
			f.reject(q)
			f.reject(retry)
			f.reject(pcObservation(sent, "--站", "2", "get", path, pcOutDir))
			f.restart()
			turn := f.z.turns[id]
			if turn.stationAnswer != want || turn.job != nil || turn.output != nil || turn.deferred != nil || len(f.z.slots) != 0 {
				t.Fatal("replayed a task or recovered an unavailable file")
			}
			tree := turnsSnapshot(f)
			saved := handoffGuardCopy(t, tree).link.Result
			if saved == nil || saved.Answer != want || saved.Files != nil || strings.Contains(saved.Answer, marker) {
				t.Fatal("unsafe native summary")
			}
			g, err := handoffGuardImport(t, tree)
			if err != nil {
				t.Fatal(err)
			}
			restored := importedHandoff(g)
			g.reject(pcObservation(restored, "--站", "2", "get", path, pcOutDir))
			finishGet(g, restored["id"].(string))
			out := g.send(zoneInput{Op: "dispatch-peek"}, "outbox")
			if out["to"] != "主控" || !slices.Equal(out["parts"].([]string), []string{"[claude] " + want}) || out["file"] != nil || out["attachment"] != nil || len(g.z.slots) != 0 {
				t.Fatal("unexpected delivery", out)
			}
			g.send(zoneInput{Op: "ack", ID: out["id"].(string)}, "ack")
			g.restart()
			claim := g.send(dispatchMsg("wrong-claim", "/取 query-"+job+".csv"), "reply")
			if claim["attachment"] != nil || len(g.z.offers) != 0 || len(g.z.slots) != 0 {
				t.Fatal("created a claim for a missing file")
			}

			// Before this receipt existed a bounded transfer refusal was
			// recorded as a generic failure. Old journals stay unchanged.
			if mode == "run" {
				prev := &f.z.history.Events[len(f.z.history.Events)-1]
				prev.Outcome.Job.Receipt = nil
				prev.Outcome.Job.Text = ""
				prev.Outcome.Failed = true
				for _, key := range []string{"state", "exit_code", "stdout", "reason", "size", "path"} {
					delete(r, key)
				}
				r["action"], r["result"] = "failed", stationFailure(prev.Outcome.Job, r)
				prev.Result = rowHash(r)
				f.restart()
				if f.z.turns[id].stationAnswer != r["result"] || len(f.z.slots) != 0 {
					t.Fatal("rewrote a legacy failure")
				}
			}
		})
	}
}

func TestTableTransferGuard(t *testing.T) {
	const id = "x1"
	for _, task := range []string{"表格查询", "表格转Excel"} {
		for _, size := range []int64{gate.LocalAttachmentLimit + 1, 32 << 20} {
			t.Run(fmt.Sprint(task, size), func(t *testing.T) {
				file := &station.OutputFile{Path: "成果/query-" + id + ".csv", Bytes: size}
				var info station.JobInfo
				info.ID, info.Task, info.State, info.Output = id, task, "done", file
				if task == "表格查询" {
					data := "valid"
					info.Query = &station.CSVQuery{Rows: 1, Columns: []string{"label"}, Preview: [][]*string{{&data}}}
				} else {
					file.Path = "成果/sheet-" + id + ".xlsx"
				}
				initial := labTask{ID: id, Task: task, State: "done", Trace: []string{"wait"}}
				ref := slotJobCheck{task: task}
				s := &localSlot{}
				// A metadata-only observation must never call a transfer.
				j, err := s.collectFixed(context.WithValue(t.Context(), deferFixedGet{}, true), initial, info, ref)
				if err != nil || !j.taskOutput(nil, false) || j.File != nil || j.Deferred != nil || j.WaitInfo != nil || j.taskOutput(nil, true) {
					t.Fatal(err, j)
				}
				summary := nativeResult{Answer: j.Text, Task: task, Slot: 1}
				if !summary.validSummary() {
					t.Fatal(summary)
				}
				for _, n := range []int64{0, gate.LocalAttachmentLimit, (32 << 20) + 1} {
					file.Bytes = n
					j.Text = fmt.Sprintf(limitedTableFormat(task), n)
					summary.Answer = j.Text
					if j.taskOutput(nil, false) || summary.validSummary() {
						t.Fatal("invalid size", n)
					}
				}
				file.Bytes = size
				j.Text = fmt.Sprintf(limitedTableFormat(task), size)
				for _, change := range []func(*labTask){
					func(v *labTask) { v.File = &labFile{Name: "hidden.csv", Data: []byte("x")} },
					func(v *labTask) { v.Trace = []string{"wait", "get"} },
					func(v *labTask) { v.Trace = []string{"wait", "xfer.pc"} },
					func(v *labTask) { v.Trace = []string{"wait", "run"} },
					func(v *labTask) { v.Text += "x" },
					func(v *labTask) { v.ID = "1" },
					func(v *labTask) { v.ResultTooLarge = true },
					func(v *labTask) { v.Saved = 1 },
				} {
					cp := j
					change(&cp)
					if cp.taskOutput(nil, false) {
						t.Fatal("invalid limited receipt", cp)
					}
				}
				j.Receipt.TransferLimited = false
				if j.taskOutput(nil, false) {
					t.Fatal("missing marker")
				}
				file.Bytes = (32 << 20) + 1
				if _, e := s.collectFixed(t.Context(), initial, info, ref); e == nil {
					t.Fatal("over worker bound")
				}
			})
		}
	}
}
