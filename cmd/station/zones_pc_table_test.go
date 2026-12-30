package main

import (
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
				if bg {
					start := f.send(pcObservation(sent, append(argv, "--bg")...), "submitted")
					if start["exit_code"] != 0 || !strings.Contains(start["stdout"].(string), task) {
						t.Fatal(start)
					}
					argv = []string{"wait", start["job"].(string)}
				}
				out := f.send(pcObservation(sent, argv...), "completed")
				marker := map[string]string{"表格概览": `列名：["item", "qty"]`, "表格统计": `"qty"（BIGINT）：不同值约 3`, "表格转Excel": "Excel：成果/sheet-", "表格查询": `  "hat"  "2"`}
				text, _ := out["stdout"].(string)
				if out["exit_code"] != 0 || !strings.Contains(text, task+"  已完成") || !strings.Contains(text, marker[task]) {
					t.Fatal(out)
				}
				last := f.z.history.Events[len(f.z.history.Events)-1]
				if last.Outcome == nil || last.Outcome.Job.Table == nil || !last.validOutcome() {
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
	r := &tableReceipt{Progress: []tableProgress{{State: "queued"}, {State: "queued"}, {State: "done"}}, Stats: &station.CSVStats{Rows: 3, Columns: []station.CSVColumnStats{{Name: "price", Type: "DECIMAL(10, 2)", Distinct: 2}}}}
	j := labTask{ID: "a", Task: "表格统计", State: "done", Table: r, Text: "统计完成，共 3 行，1 列。", Trace: []string{"run", "wait", "wait"}}
	got := row{}
	if !j.tableOutput(got, false) || strings.Count(got["stdout"].(string), "排队中") != 1 {
		t.Fatal(got)
	}
	j.Text = "统计完成，共 1 行，1 列。"
	if j.tableOutput(got, false) {
		t.Fatal("row count changed")
	}
	j.Text = "统计完成，共 3 行，1 列。"
	r.Stats.Columns[0].Type = "decimal"
	if j.tableOutput(got, false) {
		t.Fatal("invalid type")
	}
	r.Stats.Columns[0].Type = "DOUBLE"
	r.Progress[0].State = "done"
	if j.tableOutput(got, false) {
		t.Fatal("terminal observation before wait")
	}
	r.Progress[0].State = "queued"
	j.Trace = j.Trace[1:]
	if j.tableOutput(got, false) {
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
