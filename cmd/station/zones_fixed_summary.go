package main

import (
	"fmt"
	"math"
	"regexp"
	"strings"

	"wscompute/station"
)

// A snapshot carries the worker's typed result. Keep it independent from
// retrieval and from the short, private message offered to the chat.
func taskObservation(info station.JobInfo, ref slotJobCheck) *taskReceipt {
	if info.Script != nil || info.Task != ref.task {
		return nil
	}
	if d := info.Checksum; d != nil && (d.Bytes != ref.size || d.SHA256 != ref.digest || ref.expected != "" && d.SHA256 != ref.expected) {
		return nil
	}
	r := terminalObservation(info)
	r.limitPreview()
	return &r
}

var fixedCodec = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._+()/:-]{0,63}$`)

func (r *taskReceipt) mediaSummary(j labTask) (string, bool) {
	if r.CSV != nil || r.Stats != nil || r.Query != nil || r.Counts != nil || r.Checksum != nil || r.Unpacked != nil {
		return "", false
	}
	label := outputLabel(j.Task)
	if label == "" && j.Task != "自检" && j.Task != "工具自检" && j.Task != "视频信息" {
		return "", false
	}
	done := j.State == "done"
	if (r.Video != nil) != (done && j.Task == "视频信息") ||
		(r.Frame != nil) != (done && j.Task == "视频抽帧") ||
		(r.Loudness != nil) != (done && j.Task == "响度统一") ||
		r.Frame == nil && (r.Output != nil) != (done && label != "") {
		return "", false
	}
	var line string
	if v := r.Video; v != nil {
		if v.DurationMS < 0 || v.Width < 1 || v.Width > 65535 || v.Height < 1 || v.Height > 65535 || !fixedCodec.MatchString(v.Codec) {
			return "", false
		}
		ms := v.DurationMS
		line += fmt.Sprintf("\n时长：%02d:%02d:%02d.%03d\n分辨率：%d × %d\n视频编码：%s",
			ms/3600000, ms/60000%60, ms/1000%60, ms%1000, v.Width, v.Height, v.Codec)
	}
	// A video frame can carry dimensions without a separate output size.
	if f := r.Output; f != nil && (!validFixedOutputPath(j.ID, j.Task, f.Path) || f.Bytes <= 0 || f.Bytes >= 4<<30) {
		return "", false
	}
	if f := r.Frame; f != nil {
		if !validFixedOutputPath(j.ID, j.Task, f.Path) || f.Width < 1 || f.Width > 8192 ||
			f.Height < 1 || f.Height > 8192 || f.Width*f.Height > 16777216 {
			return "", false
		}
		line += fmt.Sprintf("\n图片：%s\n分辨率：%d × %d", f.Path, f.Width, f.Height)
	} else if f := r.Output; f != nil {
		line += "\n" + label + "：" + f.Path + "\n大小：" + pcSize(float64(f.Bytes))
	}
	if v := r.Loudness; v != nil {
		for _, n := range []float64{v.InputLUFS, v.OutputLUFS, v.InputDBTP, v.OutputDBTP} {
			if math.IsNaN(n) || n < -200 || n > 100 {
				return "", false
			}
		}
		line += fmt.Sprintf("\n整段响度：%.2f → %.2f LUFS\n真峰值：%.2f → %.2f dBTP", v.InputLUFS, v.OutputLUFS, v.InputDBTP, v.OutputDBTP)
	}
	return strings.TrimPrefix(line, "\n"), true
}
