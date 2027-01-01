package main

import (
	"fmt"
	"strings"
	"testing"

	"wscompute/station"
)

func runTableReceipt(f *collectionFlow, name, data, mode, expect string) (row, row) {
	f.t.Helper()
	sent := assistantFolderTurn(f, "codex", name, data)
	args := []string{"run", "表格查询", nativeInput + name, "SELECT * FROM 表"}
	if mode == "run" {
		return sent, f.send(pcObservation(sent, args...), expect)
	}
	start := f.send(pcObservation(sent, append(args, "--bg")...), "submitted")
	wait := pcObservation(sent, "wait", start["job"].(string))
	wait.PC.DeferGet = mode == "deferred"
	return sent, f.send(wait, expect)
}

func TestPCTableFailedReceiptReplay(t *testing.T) {
	for _, mode := range []string{"run", "wait", "deferred"} {
		t.Run(mode, func(t *testing.T) {
			f := collectionStart(t, false)
			sent, got := runTableReceipt(f, "bad.csv", "a,b\n1\n", mode, "failed")
			text, _ := got["stdout"].(string)
			if got["exit_code"] != 1 || got["state"] != "failed" || !strings.Contains(text, got["job"].(string)+"  表格查询  失败") || !strings.Contains(text, "列数一致") || got["path"] != nil {
				t.Fatal("terminal failure was treated as a transport error", got)
			}
			last := f.z.history.Events[len(f.z.history.Events)-1]
			if !last.validOutcome() || last.Outcome.Failed || last.Outcome.Job.Receipt == nil || last.Outcome.Job.File != nil {
				t.Fatal("invalid failed observation")
			}
			last.Outcome.Job.Text = "unexpected"
			if last.validOutcome() {
				t.Fatal("failure accepted a result")
			}
			last.Outcome.Job.Text = ""
			last.Outcome.Failed = true
			if last.validOutcome() {
				t.Fatal("transport failure carried a receipt")
			}
			last.Outcome.Failed = false
			f.restart()
			turn := f.z.turns[sent["id"].(string)]
			if turn.stationAnswer != got["result"] || turn.output != nil || turn.job != nil || len(f.z.slots) != 0 {
				t.Fatal("replayed a failed task")
			}
		})
	}
}

func TestPCTableLegacyFailedReplay(t *testing.T) {
	f := collectionStart(t, false)
	sent, got := runTableReceipt(f, "old.csv", "a,b\n1\n", "run", "failed")
	// Before failure receipts, run stored the same station observation
	// with Failed set, no table details and a generic reply only.
	last := &f.z.history.Events[len(f.z.history.Events)-1]
	last.Outcome.Job.Receipt = nil
	last.Outcome.Failed = true
	for _, k := range []string{"state", "exit_code", "stdout"} {
		delete(got, k)
	}
	last.Result = rowHash(got)
	if !last.validOutcome() {
		t.Fatal("rejected old failure")
	}
	f.restart()
	if f.z.turns[sent["id"].(string)].stationAnswer != got["result"] {
		t.Fatal("changed legacy reply")
	}
}

func wideTableBody(n int) string {
	header := make([]string, 64)
	cells := make([]string, 64)
	for i := range header {
		header[i] = fmt.Sprintf("col%d", i)
		cells[i] = strings.Repeat("&", n)
	}
	return strings.Join(header, ",") + "\n" + strings.Repeat(strings.Join(cells, ",")+"\n", 20)
}

func TestPCTableWidePreviewReplay(t *testing.T) {
	for _, mode := range []string{"run", "wait", "deferred"} {
		t.Run(mode, func(t *testing.T) {
			f := collectionStart(t, false)
			body := wideTableBody(34)
			sent, got := runTableReceipt(f, "wide.csv", body, mode, "completed")
			text, _ := got["stdout"].(string)
			path := "成果/query-" + got["job"].(string) + ".csv"
			if got["exit_code"] != 0 || !strings.Contains(text, path) || !strings.Contains(text, "结果行数：20\n列数：64\n（预览过大") || strings.Contains(text, "&&") {
				t.Fatal("expected concise query receipt", len(text))
			}
			last := f.z.history.Events[len(f.z.history.Events)-1]
			if !last.validOutcome() || len(nativeJSON(last)) > station.InlineBytes {
				t.Fatal("unbounded result")
			}
			j := last.Outcome.Job
			if mode == "deferred" {
				if j.WaitInfo == nil || j.WaitInfo.Query != nil || j.WaitInfo.Counts == nil || got["path"] != path {
					t.Fatal("missing deferred counts")
				}
				last.Revision = 17
				if last.validOutcome() {
					t.Fatal("new counters in historical revision")
				}
				f.send(pcObservation(sent, "get", path, pcOutDir+"wide.csv"), "pc-get")
			} else if j.Receipt == nil || j.Receipt.Query != nil || j.Receipt.Counts == nil {
				t.Fatal("missing counts")
			}
			f.restart()
			turn := f.z.turns[sent["id"].(string)]
			if turn.digest != digestFile([]byte(body)) || turn.output == nil || len(f.z.slots) != 0 {
				t.Fatal("CSV was not retained")
			}
		})
	}
}

func TestPCTablePreviewLimits(t *testing.T) {
	f := collectionStart(t, false)
	_, got := runTableReceipt(f, "normal.csv", wideTableBody(33), "run", "completed")
	if !strings.Contains(got["stdout"].(string), strings.Repeat("&", 33)) {
		t.Fatal("small preview elided")
	}
	f.restart()
	q := &station.CSVQuery{Rows: 20, Columns: make([]string, 64)}
	v := strings.Repeat("&", 64)
	for i := range q.Columns {
		q.Columns[i] = fmt.Sprint(i)
	}
	for len(q.Preview) < 20 {
		row := make([]*string, 64)
		for i := range row {
			row[i] = &v
		}
		q.Preview = append(q.Preview, row)
	}
	original := &taskReceipt{Progress: []taskProgress{{State: "done"}}, Query: q, Output: &station.OutputFile{Path: "成果/query-j.csv", Bytes: 1024}}
	job := labTask{ID: "j", Task: "表格查询", State: "done"}
	if len(nativeJSON(original)) <= station.InlineBytes {
		t.Fatal("fixture not large")
	}
	for _, bad := range []string{"password=not-a-real-secret", strings.Repeat("x", 65)} {
		q.Preview[19][63] = &bad
		original.limitPreview()
		if original.Query == nil || original.Counts != nil {
			t.Fatal("unsafe or malformed preview hidden")
		}
		if _, ok := original.stdout(job); ok {
			t.Fatal("unsafe receipt")
		}
		if _, counts := limitTablePreview(q, q); counts != nil {
			t.Fatal("unsafe deferred receipt")
		}
	}
	q.Preview[19][63] = &v
	original.limitPreview()
	if _, ok := original.stdout(job); !ok || original.Counts == nil {
		t.Fatal("valid preview rejected")
	}
	original.Counts.Columns = 65
	if _, ok := original.stdout(job); ok {
		t.Fatal("invalid count")
	}
	original.Counts.Columns = 64
	original.Query = &station.CSVQuery{Rows: 0, Columns: []string{"x"}, Preview: [][]*string{}}
	if _, ok := original.stdout(job); ok {
		t.Fatal("mixed full and partial previews")
	}
}
