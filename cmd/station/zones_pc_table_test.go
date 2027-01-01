package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"

	"wscompute/station"
)

func TestPCTableReceipt(t *testing.T) {
	for _, task := range []string{"表格概览", "表格统计", "表格转Excel", "表格查询"} {
		for _, bg := range []bool{false, true} {
			label := task
			if bg {
				label += "-wait"
			}
			t.Run(label, func(t *testing.T) {
				f := collectionStart(t, false)
				f.send(inboundMsg("one", "sales.csv", "item,qty\nhat,2\ncup,3\nhat,1\n", 0), "buffer")
				f.send(dispatchMsg("caption", "@codex 请核对表格"), "buffer")
				f.inFlush(4)
				sent := tickSent(f)
				argv := []string{"run", task, nativeInput + "sales.csv"}
				if task == "表格查询" {
					argv = append(argv, "SELECT * FROM 表")
				}
				var receipt row
				if bg {
					start := f.send(pcObservation(sent, append(argv, "--bg")...), "submitted")
					if start["exit_code"] != 0 || !strings.Contains(start["stdout"].(string), task) {
						t.Fatal(start)
					}
					argv = []string{"wait", start["job"].(string)}
					receipt = cancelFinished(f, sent, argv[1], "done")
				}
				out := f.send(pcObservation(sent, argv...), "completed")
				if bg && receipt["stdout"] != out["stdout"] {
					t.Fatal(receipt, out)
				}
				marker := map[string]string{"表格概览": `列名：["item", "qty"]`, "表格统计": `"qty"（BIGINT）：不同值约 3`, "表格转Excel": "Excel：成果/sheet-", "表格查询": `  "hat"  "2"`}
				text, _ := out["stdout"].(string)
				if out["exit_code"] != 0 || !strings.Contains(text, task+"  已完成") || !strings.Contains(text, marker[task]) {
					t.Fatal(out)
				}
				last := f.z.history.Events[len(f.z.history.Events)-1]
				if last.Outcome == nil || last.Outcome.Job.Receipt == nil || !last.validOutcome() {
					t.Fatal("missing receipt")
				}
				f.restart()
				if got := f.z.turns[sent["id"].(string)].stationAnswer; got != out["result"] || strings.Contains(got, "hat") {
					t.Fatal("mixed private answer and terminal detail")
				}
			})
		}
	}
}

func TestPCTableValidation(t *testing.T) {
	name := "x\u00a0y\u2061z\U000e0010"
	if got := tablePrintable(name); got != `"x\u00a0y\u2061z\udb40\udc10"` {
		t.Fatal(got)
	}
	if _, ok := tableOverview(&station.CSVOverview{Rows: 32 << 20, Columns: []string{"", strings.Repeat("名", 128)}}); !ok {
		t.Fatal("boundary")
	}
	if _, ok := tableOverview(&station.CSVOverview{Rows: 32<<20 + 1, Columns: []string{"a"}}); ok {
		t.Fatal("row range")
	}
	r := &taskReceipt{Progress: []taskProgress{{State: "queued"}, {State: "queued"}, {State: "done"}}, Stats: &station.CSVStats{Rows: 3, Columns: []station.CSVColumnStats{{Name: "price", Type: "DECIMAL(10, 2)", Distinct: 2}}}}
	j := labTask{ID: "a", Task: "表格统计", State: "done", Receipt: r, Text: "统计完成，共 3 行，1 列。", Trace: []string{"run", "wait", "wait"}}
	got := row{}
	if !j.taskOutput(got, false) || strings.Count(got["stdout"].(string), "排队中") != 1 {
		t.Fatal(got)
	}
	j.Text = "统计完成，共 1 行，1 列。"
	if j.taskOutput(got, false) {
		t.Fatal("row count changed")
	}
	j.Text = "统计完成，共 3 行，1 列。"
	r.Stats.Columns[0].Type = "decimal"
	if j.taskOutput(got, false) {
		t.Fatal("invalid type")
	}
	r.Stats.Columns[0].Type = "DOUBLE"
	r.Progress[0].State = "done"
	if j.taskOutput(got, false) {
		t.Fatal("terminal observation before wait")
	}
	r.Progress[0].State = "queued"
	j.Trace = j.Trace[1:]
	if j.taskOutput(got, false) {
		t.Fatal("extra observation")
	}
}

func TestPCTableWaitingStation(t *testing.T) {
	f := collectionStart(t, false)
	if _, e := f.z.manager.LoadHostProfile([]byte("COMPUTE=task\nCOMPUTE_STATIONS=1\n")); e != nil {
		t.Fatal(e)
	}
	const offer = `{"slots":[{"slot":3,"pending":{"expires":"2023-11-14T22:13:21Z","matched":true}}]}`
	s := telemetryAdmin(f, offer)
	if len(s.Stations) != 3 || !s.Stations[2].Waiting || s.Stations[2].Paired || !f.z.history.Events[len(f.z.history.Events)-1].AllSlots {
		t.Fatal(s)
	}
	f.z.legacySlotList = true
	if old, err := f.z.stationView("ws01"); err != nil || len(old.Stations) != 2 {
		t.Fatal(old, err)
	}
	f.z.legacySlotList = false
	f.inFlush(1)
	if got := telemetryAdmin(f, ""); len(got.Stations) != 2 || f.z.history.Events[len(f.z.history.Events)-1].AllSlots {
		t.Fatal(got)
	}
}

func TestPCArchiveReceipts(t *testing.T) {
	const body = "abc"
	for _, kind := range []string{"ZIP打包", "ZIP解包", "文件校验"} {
		for _, bg := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/bg=%t", kind, bg), func(t *testing.T) {
				f := collectionStart(t, false)
				name, data := "样本.txt", body
				if kind == "ZIP解包" {
					var buf bytes.Buffer
					w := zip.NewWriter(&buf)
					entry, e := w.Create(name)
					if e != nil {
						t.Fatal(e)
					}
					if _, e = entry.Write([]byte(body)); e != nil {
						t.Fatal(e)
					}
					if e = w.Close(); e != nil {
						t.Fatal(e)
					}
					name, data = "样本.zip", buf.String()
				}
				sent := assistantFolderTurn(f, "codex", name, data)
				args := []string{"run", kind, nativeInput + name}
				var receipt row
				if bg {
					s := f.send(pcObservation(sent, append(args, "--bg")...), "submitted")
					if s["exit_code"] != 0 || !strings.HasPrefix(s["stdout"].(string), s["job"].(string)+"  "+kind+"  ") {
						t.Fatal(s)
					}
					args = []string{"wait", s["job"].(string)}
					receipt = cancelFinished(f, sent, args[1], "done")
				}
				v := f.send(pcObservation(sent, args...), "completed")
				if bg {
					for _, key := range []string{"stdout", "path", "size", "files", "sha256"} {
						if receipt[key] != v[key] {
							t.Fatal(key, receipt, v)
						}
					}
				}
				job := v["job"].(string)
				text, _ := v["stdout"].(string)
				stateLine := job + "  " + kind + "  已完成"
				doneLine := stateLine + "  " + kind + "完成"
				if v["exit_code"] != 0 || strings.Count(text, doneLine+"\n") != 1 || strings.HasSuffix(text, "\n") {
					t.Fatal(v)
				}
				if bg {
					f.reject(pcObservation(sent, args...))
				}
				event := len(f.z.history.Events) - 1
				last := f.z.history.Events[event]
				if last.Outcome == nil || last.Outcome.Job.Receipt == nil || !last.validOutcome() {
					t.Fatal("missing receipt")
				}
				list := f.send(pcObservation(sent, "jobs"), "jobs")
				if list["stdout"] != doneLine || list["exit_code"] != 0 || len(f.z.history.Events) != event+1 {
					t.Fatal("wrong terminal summary or history changed", list)
				}
				switch kind {
				case "ZIP打包":
					src := "成果/packed-" + job + ".zip"
					size := len(last.Outcome.Job.File.Data)
					if v["path"] != src || v["size"] != int64(size) || !strings.HasSuffix(text, "ZIP："+src+"\n大小："+pcSize(float64(size))) {
						t.Fatal(v)
					}
				case "ZIP解包":
					src := "成果/unpacked-" + job
					if v["path"] != src || v["size"] != int64(len(body)) || v["files"] != 1 || !strings.HasSuffix(text, "目录："+src+"\n文件：1 个，3 B") {
						t.Fatal(v)
					}
					root := v["path"].(string)
					assistantFolderLS(f, sent, 1, root, true, 1)
					get := pcObservation(sent, "get", root+"/样本.txt")
					collected := f.send(get, "pc-get")
					if collected["sha256"] != digestFile([]byte(body)) {
						t.Fatal(collected)
					}
					f.reject(get)
				case "文件校验":
					sum := digestFile([]byte(body))
					if v["sha256"] != sum || v["size"] != int64(3) || !strings.HasSuffix(text, "SHA-256："+sum+"\n大小：3 字节") {
						t.Fatal(v)
					}
				}
				f.restart()
				turn := f.z.turns[sent["id"].(string)]
				if turn.stationAnswer != v["result"] || len(f.z.slots) > 0 {
					t.Fatal("changed private reply or repeated run")
				}
				if !bg {
					replayFileMessage(f, event, v, kind+"完成", "")
				}
			})
		}
	}
}

// A pre-change foreground receipt has the same result and progress states.
// Only the last line of the observed terminal output and its hash differ.
func replayFileMessage(f *collectionFlow, event int, v row, current, old string) {
	f.t.Helper()
	rec := &f.z.history.Events[event]
	p := rec.Outcome.Job.Receipt.Progress
	text := v["stdout"].(string)
	if len(p) == 0 || p[len(p)-1].Message != current || rec.Result != rec.resultHash(v) ||
		strings.Count(text, "  "+current) != 1 {
		f.t.Fatal("new message not preserved on restart")
	}
	p[len(p)-1].Message = old
	suffix := ""
	if old != "" {
		suffix = "  " + old
	}
	v["stdout"] = strings.Replace(text, "  "+current, suffix, 1)
	rec.Result = rec.resultHash(v)
	legacyHash := rec.Result
	f.restart()
	legacy := f.z.history.Events[event]
	p = legacy.Outcome.Job.Receipt.Progress
	if len(p) == 0 || p[len(p)-1].Message != old || legacy.Result != legacyHash ||
		len(f.z.slots) != 0 || f.z.turns[v["id"].(string)].stationAnswer != v["result"] {
		f.t.Fatal("replay rewrote the old message or ran another job")
	}
}

func TestPCArchiveFailedChecksum(t *testing.T) {
	for _, bg := range []bool{false, true} {
		f := collectionStart(t, false)
		sent := assistantFolderTurn(f, "codex", "a.txt", "abc")
		args := []string{"run", "文件校验", nativeInput + "a.txt", strings.Repeat("0", 64)}
		want := "SHA-256 不一致，实际 SHA-256：" + digestFile([]byte("abc"))
		if bg {
			sub := f.send(pcObservation(sent, append(args, "--bg")...), "submitted")
			if sub["exit_code"] != 0 {
				t.Fatal(sub)
			}
			args = []string{"wait", sub["job"].(string)}
			if reply := cancelFinished(f, sent, args[1], "failed"); !strings.HasSuffix(reply["stdout"].(string), "  "+want) || reply["sha256"] != nil {
				t.Fatal(reply)
			}
		}
		got := f.send(pcObservation(sent, args...), "failed")
		text, _ := got["stdout"].(string)
		line := got["job"].(string) + "  文件校验  失败  " + want
		if got["exit_code"] != 1 || !strings.HasSuffix(text, line) ||
			got["sha256"] != nil || got["path"] != nil || got["size"] != nil {
			t.Fatal(got)
		}
		event := len(f.z.history.Events) - 1
		list := f.send(pcObservation(sent, "jobs"), "jobs")
		if list["stdout"] != line || list["exit_code"] != 0 || len(f.z.history.Events) != event+1 {
			t.Fatal("wrong failure summary or history changed", list)
		}
		f.restart()
		if turn := f.z.turns[sent["id"].(string)]; turn.output != nil || turn.stationAnswer != got["result"] {
			t.Fatal("published a failed checksum")
		}
		if !bg {
			replayFileMessage(f, event, got, want, "SHA-256 与指定值不一致")
		}
	}
}

func TestPCArchiveValidation(t *testing.T) {
	j := labTask{ID: "x", Task: "ZIP解包", State: "done", Trace: []string{"wait"}, Text: "解包完成，共 1 个文件，3 字节。"}
	u := &station.UnpackedArchive{Path: "成果/unpacked-x", Files: 1, Bytes: 3}
	r := &taskReceipt{Progress: []taskProgress{{State: "done"}}, Unpacked: u}
	j.Receipt = r
	if !j.taskOutput(nil, false) {
		t.Fatal("valid extraction")
	}
	u.Bytes = 4
	if j.taskOutput(nil, false) {
		t.Fatal("summary disagreement")
	}
	for _, bad := range []station.UnpackedArchive{{Path: "成果/unpacked-y"}, {Path: u.Path, Files: 2049}, {Path: u.Path, Bytes: 1<<30 + 1}, {Path: u.Path, Files: -1}} {
		r.Unpacked = &bad
		if _, ok := r.stdout(j); ok {
			t.Fatal("invalid directory", bad)
		}
	}
	j.Task = "文件校验"
	r.Unpacked = nil
	sum := strings.Repeat("a", 64)
	r.Checksum = &station.ArchiveDigest{SHA256: sum, Bytes: 3}
	j.Text = "文件.txt 共 3 字节，SHA-256 为 " + sum
	if !j.taskOutput(nil, false) {
		t.Fatal("valid digest")
	}
	r.Checksum.SHA256 = strings.Repeat("b", 64)
	if j.taskOutput(nil, false) {
		t.Fatal("summary digest disagreement")
	}
	r.Checksum.SHA256 = strings.ToUpper(sum)
	if _, ok := r.stdout(j); ok {
		t.Fatal("uppercase digest")
	}
	r.Checksum.SHA256 = sum
	r.Checksum.Bytes = 4<<30 + 1
	if _, ok := r.stdout(j); ok {
		t.Fatal("oversized digest input")
	}
	j.Task = "ZIP打包"
	r.Output = &station.OutputFile{Path: "成果/packed-x.zip", Bytes: 5}
	if _, ok := r.stdout(j); ok {
		t.Fatal("mixed results")
	}
	r.Checksum = nil
	r.Output.Path = "成果/packed-y.zip"
	if _, ok := r.stdout(j); ok {
		t.Fatal("wrong archive")
	}
}
