package main

import (
	"fmt"

	"wscompute/gate"
)

// The query worker can finish a 32 MiB CSV. This is an observation
// boundary for table outputs only, never a larger download allowance.
func limitedTableSize(task string, n int64) bool {
	return (task == "表格查询" || task == "表格转Excel") && n > gate.LocalAttachmentLimit && n <= 32<<20
}

func limitedTableFormat(task string) string {
	return task + "已完成，生成 %d 字节的文件。成果超过 20 MiB 传输上限，未下载。"
}

// taskOutput already checked the precise filename, task, preview and
// progress. A summary can only replace a file for a finished result,
// before any download. Never recover an interrupted or partial get here.
func (j labTask) validLimitedTable() bool {
	f := j.Receipt.Output
	if f == nil || j.State != "done" || !limitedTableSize(j.Task, f.Bytes) ||
		j.Text != fmt.Sprintf(limitedTableFormat(j.Task), f.Bytes) || j.File != nil ||
		j.ReceiverProcess || j.Reused != 0 || j.Saved != 0 || j.SavedBytes != 0 || j.ResultTooLarge ||
		len(j.Trace) == 0 || j.Upload != nil && (j.Upload.Interrupted || j.Trace[0] == "wait") {
		return false
	}
	// A background collection has only waits. A foreground run can
	// include input uploads followed by a single run and zero or more waits.
	started := j.Trace[0] == "wait"
	for _, op := range j.Trace {
		if started {
			if op != "wait" {
				return false
			}
			continue
		}
		switch op {
		case "put", "xfer.pc", "chunk", "commit":
		case "run":
			started = true
		default:
			return false
		}
	}
	return started
}
