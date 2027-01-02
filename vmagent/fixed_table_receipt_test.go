package vmagent

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

var tableReceiptTasks = []string{"表格概览", "表格统计", "表格查询", "表格转Excel"}

func receiptTask(name string, files ...string) station.TaskRequest {
	if name == "表格查询" {
		files = append(files, "SELECT * FROM 表")
	}
	return station.TaskRequest{Task: name, Args: files}
}

func tableReceiptCall(t *testing.T, j *FixedJobs, kind string, v any) proto.Msg {
	t.Helper()
	request, err := proto.NewMsg(kind, 123, v)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := j.Handle(t.Context(), request)
	if err != nil || reply.ID != request.ID {
		t.Fatal(reply, err)
	}
	return reply
}

func checkTableRejection(t *testing.T, j *FixedJobs, q station.TaskRequest, code, message string) {
	t.Helper()
	before := j.Summaries()
	reply := tableReceiptCall(t, j, "run", q)
	var fields map[string]string
	if reply.T != "error" || reply.Decode(&fields) != nil || !maps.Equal(fields, map[string]string{"code": code, "msg": message}) {
		t.Fatalf("%s %v: expected %s before admission, got %s %s", q.Task, q.Args, code, reply.T, reply.Body)
	}
	if !slices.Equal(j.Summaries(), before) {
		t.Fatal("rejected file changed the job history")
	}
}

func TestFixedTableAdmission(t *testing.T) {
	f := newTestFolder(t, -1)
	j := NewFixedJobs(f, 1)
	defer j.Close()
	// Nothing can run, including a 32 MiB synthetic boundary file.
	if err := j.ReserveVM(j.ResourceLimits().MemoryMB); err != nil {
		t.Fatal(err)
	}
	write := func(path string, size int64) {
		t.Helper()
		file, err := f.desktop.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Truncate(size); err != nil {
			file.Close()
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	write("素材/一字节.csv", 1)
	write("素材/空.csv", 0)
	write("素材/上限.csv", 32<<20)
	write("素材/超限.csv", 32<<20+1)
	if err := f.desktop.Mkdir("素材/目录.csv", 0700); err != nil {
		t.Fatal(err)
	}
	for _, task := range tableReceiptTasks {
		t.Run(task, func(t *testing.T) {
			code := "badcsv"
			msg := "表格任务只接受带表头的 UTF-8 逗号分隔 CSV，文件不能为空且不能超过 32 MiB"
			if task == "表格查询" {
				code = "badtable"
				msg = "查询接受 1 至 8 份 CSV、Parquet 或 JSON 文件，每份须在 32 MiB 以内且不能为空"
			}
			for _, invalid := range []string{"素材/空.csv", "素材/超限.csv", "素材/目录.csv"} {
				checkTableRejection(t, j, receiptTask(task, invalid), code, msg)
			}
			for _, absent := range []string{"素材/不存在.csv", "素材/无目录/不存在.csv"} {
				checkTableRejection(t, j, receiptTask(task, absent), "notfound", "没有这个文件或文件夹")
			}
			for _, valid := range []string{"素材/一字节.csv", "素材/上限.csv"} {
				row, err := j.submit(receiptTask(task, valid))
				if err != nil || row.info.ID == "" || row.info.State != "queued" || row.info.Message != "" {
					t.Fatal(row, err)
				}
				info, err := j.action(row.info.ID, true)
				if err != nil || info.State != "cancelled" || info.Message != "" {
					t.Fatal(info, err)
				}
			}
		})
	}
	// An unused eighth input is still checked. Follow argument order.
	inputs := make([]string, 8)
	for i := range inputs {
		inputs[i] = "素材/一字节.csv"
	}
	inputs[7] = "素材/无.jsonl"
	checkTableRejection(t, j, receiptTask("表格查询", inputs...), "notfound", "没有这个文件或文件夹")
	inputs[6] = "素材/空.csv"
	checkTableRejection(t, j, receiptTask("表格查询", inputs...), "badtable", "查询接受 1 至 8 份 CSV、Parquet 或 JSON 文件，每份须在 32 MiB 以内且不能为空")
	if _, err := f.desktop.Lstat("素材/无目录"); !os.IsNotExist(err) {
		t.Fatal("read-only check created a parent", err)
	}
	j.SetPermissions(false, false)
	for _, name := range []string{"素材/空.csv", "素材/无.csv", "素材/一字节.csv"} {
		checkTableRejection(t, j, receiptTask("表格统计", name), "disabled", "当前策略不允许该操作")
	}
}

func TestFixedTableTerminalMessage(t *testing.T) {
	for _, task := range tableReceiptTasks {
		t.Run(task, func(t *testing.T) {
			f := newTestFolder(t, -1)
			j := NewFixedJobs(f, 1)
			defer j.Close()
			const input = "素材/数据.csv"
			if err := f.desktop.WriteFile(input, []byte("项目,件数\n样品,2\n"), 0600); err != nil {
				t.Fatal(err)
			}
			row, err := j.submit(receiptTask(task, input))
			if err != nil {
				t.Fatal(err)
			}
			info := waitFixed(t, row)
			if info.State != "done" || info.Step != "" || info.Message != task+"完成" {
				t.Fatal("missing completion message", info)
			}
			for _, kind := range []string{"wait", "cancel", "wait"} {
				reply := tableReceiptCall(t, j, kind, station.TaskAction{ID: info.ID})
				var got station.JobInfo
				if reply.T != "reply" || reply.Decode(&got) != nil || got.ID != info.ID || got.State != "done" ||
					got.Step != "" || got.Message != task+"完成" || got.Task != task ||
					(got.CSV != nil) != (task == "表格概览") || (got.Stats != nil) != (task == "表格统计") ||
					(got.Query != nil) != (task == "表格查询") || (got.Output != nil) != (task == "表格查询" || task == "表格转Excel") {
					t.Fatalf("%s: %s", kind, reply.Body)
				}
				if got.Output != nil {
					raw, err := f.desktop.ReadFile(got.Output.Path)
					if err != nil || len(raw) == 0 || int64(len(raw)) != got.Output.Bytes || f.AddedBytes() != got.Output.Bytes {
						t.Fatal("output and receipt disagree", got.Output, err)
					}
				}
			}
			data, err := json.Marshal(j.Summaries())
			var summary []map[string]string
			if err != nil || json.Unmarshal(data, &summary) != nil || len(summary) != 1 ||
				!maps.Equal(summary[0], map[string]string{"id": info.ID, "task": task, "state": "done", "message": task + "完成"}) {
				t.Fatalf("unexpected list fields %s (%v)", data, err)
			}
		})
	}
}

func TestFixedTableRecheckAfterAdmission(t *testing.T) {
	for _, task := range tableReceiptTasks {
		t.Run(task, func(t *testing.T) {
			f := newTestFolder(t, -1)
			j := NewFixedJobs(f, 1)
			defer j.Close()
			if err := j.ReserveVM(j.ResourceLimits().MemoryMB); err != nil {
				t.Fatal(err)
			}
			const src = "素材/待处理.csv"
			if err := f.desktop.WriteFile(src, []byte("a,b\n1,2\n"), 0600); err != nil {
				t.Fatal(err)
			}
			row, err := j.submit(receiptTask(task, src))
			if err != nil || row.info.State != "queued" {
				t.Fatal(row, err)
			}
			if err := f.desktop.WriteFile(src, nil, 0600); err != nil {
				t.Fatal(err)
			}
			j.ReleaseVM()
			if got := waitFixed(t, row); got.State != "failed" || got.Message == "" || strings.Contains(got.Message, "完成") ||
				got.Output != nil || got.CSV != nil || got.Query != nil || got.Stats != nil || f.AddedBytes() != 0 {
				t.Fatal(got)
			}
		})
	}
}

func TestFixedTableHistoryCapacity(t *testing.T) {
	f := newTestFolder(t, -1)
	j := NewFixedJobs(f, 1)
	defer j.Close()
	if err := j.ReserveVM(j.ResourceLimits().MemoryMB); err != nil {
		t.Fatal(err)
	}
	for range station.FixedHistory {
		if _, err := j.submit(station.TaskRequest{Task: "自检"}); err != nil {
			t.Fatal(err)
		}
	}
	first := j.rows[0].info.ID
	if _, err := j.action(first, true); err != nil {
		t.Fatal(err)
	}
	// This cancelled row is now the only one eligible for eviction.
	select {
	case <-j.Changes():
	default:
	}
	checkTableRejection(t, j, receiptTask("表格概览", "素材/无.csv"), "notfound", "没有这个文件或文件夹")
	if len(j.rows) != station.FixedHistory || j.rows[0].info.ID != first {
		t.Fatal("admission failure evicted the oldest history row")
	}
	select {
	case <-j.Changes():
		t.Fatal("a refused request signalled a queue change")
	default:
	}
	if err := f.desktop.WriteFile("素材/列.csv", []byte("列\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := j.submit(receiptTask("表格概览", "素材/列.csv")); err != nil {
		t.Fatal(err)
	}
	if len(j.rows) != station.FixedHistory || j.rows[0].info.ID == first {
		t.Fatal("valid input did not reuse the cancelled row")
	}
	checkTableRejection(t, j, receiptTask("表格概览", "素材/列.csv"), "busy", "任务队列已满")
}

func TestFixedTableBusyLaneAndCancellation(t *testing.T) {
	f := newTestFolder(t, -1)
	j := NewFixedJobs(f, 1)
	defer j.Close()
	const input = "素材/开始.csv"
	if err := f.desktop.WriteFile(input, []byte("列\n1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// A publishing worker may own this lane and be waiting for the queue
	// lock. Admission only checks metadata, so it must not wait for the lane.
	f.lane <- struct{}{}
	defer func() { <-f.lane }()
	for _, task := range tableReceiptTasks {
		type accepted struct {
			row *taskRow
			err error
		}
		result := make(chan accepted, 1)
		go func() {
			row, err := j.submit(receiptTask(task, input))
			result <- accepted{row, err}
		}()
		select {
		case <-time.After(5 * time.Second):
			t.Fatal("admission waited for the file lane")
		case got := <-result:
			if got.err != nil {
				t.Fatal(got.err)
			}
			id := got.row.info.ID
			if info, err := j.action(id, false); err != nil || info.State != "running" || info.Message != "" {
				t.Fatal(info, err)
			}
			if info, err := j.action(id, true); err != nil || info.State != "cancelling" || info.Message != "" {
				t.Fatal(info, err)
			}
			if info := waitFixed(t, got.row); info.State != "cancelled" || info.Message != "" || info.Step != "" ||
				info.Output != nil || info.CSV != nil || info.Query != nil || info.Stats != nil {
				t.Fatal(info)
			}
		}
	}
}

func TestFixedTablePublishFailure(t *testing.T) {
	for _, task := range []string{"表格查询", "表格转Excel"} {
		f := newTestFolder(t, 0)
		j := NewFixedJobs(f, 1)
		defer j.Close()
		const src = "素材/超过配额.csv"
		if err := f.desktop.WriteFile(src, []byte("列\n1\n"), 0600); err != nil {
			t.Fatal(err)
		}
		row, err := j.submit(receiptTask(task, src))
		if err != nil {
			t.Fatal(err)
		}
		info := waitFixed(t, row)
		if info.State != "failed" || info.Message == "" || strings.Contains(info.Message, "完成") ||
			info.Query != nil || info.Output != nil || f.AddedBytes() != 0 {
			t.Fatal("failed publication acquired a successful receipt", info)
		}
	}
}
