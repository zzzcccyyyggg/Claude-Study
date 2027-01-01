package main

import (
	"fmt"
	"math"
	"strings"

	"wscompute/station"
)

type fixedWait struct {
	// Revision 40 records visible progress text. Older rows retain their
	// state-only transcript and the exact quoting of their original hash.
	Progress []taskProgress          `json:"progress,omitempty"`
	States   []string                `json:"states,omitempty"`
	Frame    *station.VideoFrame     `json:"frame,omitempty"`
	Query    *station.CSVQuery       `json:"query,omitempty"`
	Counts   *tableCounts            `json:"query_counts,omitempty"`
	Loudness *station.LoudnessResult `json:"loudness,omitempty"`
}

func outputLabel(task string) string { return nativeOutputFormat(task).Label }

func (w *fixedWait) valid(job labTask) bool {
	if w == nil || job.Deferred == nil || (w.Frame != nil) != (job.Task == "视频抽帧") ||
		(w.Query != nil || w.Counts != nil) != (job.Task == "表格查询") ||
		w.Counts != nil && (w.Query != nil || !w.Counts.valid()) ||
		(w.Loudness != nil) != (job.Task == "响度统一") {
		return false
	}
	if f := w.Frame; f != nil {
		return f.Path == job.Deferred.Path && f.Width >= 1 && f.Width <= 8192 && f.Height >= 1 && f.Height <= 8192 && f.Width*f.Height <= 16777216
	}
	if l := w.Loudness; l != nil {
		for _, v := range []float64{l.InputLUFS, l.OutputLUFS, l.InputDBTP, l.OutputDBTP} {
			if math.IsNaN(v) || v < -200 || v > 100 {
				return false
			}
		}
	}
	if q := w.Query; q != nil {
		if !validTableQuery(q) {
			return false
		}
		if raw := nativeJSON(q); len(raw) > station.InlineBytes || restrictedJSON(raw) {
			return false
		}
	}
	return true
}

func (w *fixedWait) receipt(j labTask) *taskReceipt {
	if w == nil || w.Progress == nil || w.States != nil || j.Deferred == nil {
		return nil
	}
	r := &taskReceipt{Progress: w.Progress, Frame: w.Frame, Query: w.Query, Counts: w.Counts, Loudness: w.Loudness}
	if j.Deferred.Bytes != -1 {
		r.Output = j.Deferred
	}
	return r
}

func (w *fixedWait) validStates(j labTask) bool {
	if w != nil && w.Progress != nil {
		_, ok := w.receipt(j).stdout(j)
		return ok && matchesProgress(w.Progress, len(j.Trace))
	}
	if w == nil || len(w.States) != len(j.Trace) || len(w.States) == 0 || w.States[len(w.States)-1] != "done" {
		return false
	}
	for _, s := range w.States[:len(w.States)-1] {
		if !slotJobPending(s) {
			return false
		}
	}
	return true
}

func (w *fixedWait) stdout(j labTask) string {
	if w.Progress != nil {
		text, _ := w.receipt(j).stdout(j)
		return text
	}
	var lines []string
	labels := map[string]string{"queued": "排队中", "running": "运行中", "cancelling": "正在取消", "done": "已完成"}
	for i, state := range w.States {
		if i == 0 || state != w.States[i-1] {
			lines = append(lines, j.ID+"  "+j.Task+"  "+labels[state])
		}
	}
	lines = append(lines, outputLabel(j.Task)+"："+j.Deferred.Path)
	if f := w.Frame; f != nil {
		lines = append(lines, fmt.Sprintf("分辨率：%d × %d", f.Width, f.Height))
	} else {
		lines = append(lines, "大小："+pcSize(float64(j.Deferred.Bytes)))
	}
	if l := w.Loudness; l != nil {
		lines = append(lines, fmt.Sprintf("整段响度：%.2f → %.2f LUFS\n真峰值：%.2f → %.2f dBTP", l.InputLUFS, l.OutputLUFS, l.InputDBTP, l.OutputDBTP))
	}
	if w.Counts != nil {
		lines = append(lines, w.Counts.text())
	}
	if q := w.Query; q != nil {
		lines = append(lines, fmt.Sprintf("结果行数：%d", q.Rows), "列名："+pcOutputJSON(q.Columns))
		for _, row := range q.Preview {
			var cells []string
			for _, v := range row {
				s := "NULL"
				if v != nil {
					s = pcOutputJSON(*v)
				}
				cells = append(cells, s)
			}
			lines = append(lines, "  "+strings.Join(cells, "  "))
		}
		if q.Rows > int64(len(q.Preview)) {
			lines = append(lines, fmt.Sprintf("（只显示前 %d 行，全部结果在上面的 CSV 里，需要时用 pc get 取回）", len(q.Preview)))
		}
	}
	return strings.Join(lines, "\n")
}
