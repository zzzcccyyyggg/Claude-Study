package main

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"wscompute/station"
)

type fixedWait struct {
	States   []string                `json:"states,omitempty"`
	Frame    *station.VideoFrame     `json:"frame,omitempty"`
	Query    *station.CSVQuery       `json:"query,omitempty"`
	Loudness *station.LoudnessResult `json:"loudness,omitempty"`
}

func outputLabel(task string) string {
	switch task {
	case "ZIP打包":
		return "ZIP"
	case "PDF转图片":
		return "图片包"
	case "视频截取", "视频转码", "视频预览", "视频拼接", "按剪辑单渲染", "加字幕", "字幕直显":
		return "视频"
	case "OCR文字识别", "语音转文字":
		return "文字"
	case "视频缩略图", "图片改尺寸", "图片转格式", "图片裁剪", "图片放大", "视频抽帧":
		return "图片"
	case "文档转Word":
		return "Word"
	case "表格转Excel":
		return "Excel"
	case "表格查询":
		return "结果"
	case "PDF合并", "PDF拆分", "文档转PDF":
		return "PDF"
	case "提取音频":
		return "音频"
	case "响度统一", "音频切分":
		return "成果"
	}
	return ""
}

func (w *fixedWait) valid(job labTask) bool {
	if w == nil || job.Deferred == nil || (w.Frame != nil) != (job.Task == "视频抽帧") ||
		(w.Query != nil) != (job.Task == "表格查询") || (w.Loudness != nil) != (job.Task == "响度统一") {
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
		if q.Rows < 0 || len(q.Columns) < 1 || len(q.Columns) > 64 || q.Preview == nil || int64(len(q.Preview)) != min(q.Rows, 20) {
			return false
		}
		for _, col := range q.Columns {
			if col == "" || utf8.RuneCountInString(col) > 128 {
				return false
			}
		}
		for _, row := range q.Preview {
			if len(row) != len(q.Columns) {
				return false
			}
			for _, v := range row {
				if v != nil && utf8.RuneCountInString(*v) > 64 {
					return false
				}
			}
		}
		if raw := nativeJSON(q); len(raw) > station.InlineBytes || restrictedJSON(raw) {
			return false
		}
	}
	return true
}

func (w *fixedWait) validStates(j labTask) bool {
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
