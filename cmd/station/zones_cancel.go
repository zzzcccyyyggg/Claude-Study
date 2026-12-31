package main

import (
	"fmt"
	"math"
	"regexp"

	"wscompute/station"
)

// A cancel acknowledgement is a single station observation, never an
// attachment or a right to collect one. Store only the typed fields the
// client prints, so the workspace and offline replay can validate them too.
type cancelReceipt struct {
	tableReceipt
	Video    *station.VideoInfo      `json:"video,omitempty"`
	Frame    *station.VideoFrame     `json:"frame,omitempty"`
	Loudness *station.LoudnessResult `json:"loudness,omitempty"`
}

func cancelObservation(info station.JobInfo, ref slotJobCheck) *cancelReceipt {
	if info.Script != nil || info.Task != ref.task {
		return nil
	}
	if d := info.Checksum; d != nil && (d.Bytes != ref.size || d.SHA256 != ref.digest || ref.expected != "" && d.SHA256 != ref.expected) {
		return nil
	}
	r := &cancelReceipt{tableReceipt: terminalObservation(info), Video: info.Video, Frame: info.Frame, Loudness: info.Loudness}
	r.limitPreview()
	return r
}

var cancelCodec = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._+()/:-]{0,63}$`)

func (r *cancelReceipt) stdout(j labTask) (string, bool) {
	if r == nil || !validSlotJob(j.ID, j.Task, j.State) || r.TransferLimited ||
		len(r.Progress) != 1 || r.Progress[0].State != j.State {
		return "", false
	}
	if tableTask(j.Task) || archiveTask(j.Task) {
		if r.Video != nil || r.Frame != nil || r.Loudness != nil {
			return "", false
		}
		return r.tableReceipt.stdout(j)
	}
	if r.CSV != nil || r.Stats != nil || r.Query != nil || r.Counts != nil || r.Checksum != nil || r.Unpacked != nil {
		return "", false
	}
	if raw := nativeJSON(r); len(raw) > 32<<10 || restrictedJSON(raw) {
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
	line, ok := r.Progress[0].line(j)
	if !ok {
		return "", false
	}
	if v := r.Video; v != nil {
		if v.DurationMS < 0 || v.Width < 1 || v.Width > 65535 || v.Height < 1 || v.Height > 65535 || !cancelCodec.MatchString(v.Codec) {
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
	return line, true
}

func (j labTask) cancelOutput(out row) bool {
	if len(j.Trace) != 1 || j.Trace[0] != "cancel" || j.File != nil || j.Text != "" || j.Table != nil ||
		j.WaitInfo != nil || j.Deferred != nil || j.ReadyImage != nil || j.Upload != nil || j.ResultTooLarge ||
		j.ReceiverProcess || j.Reused != 0 || j.Saved != 0 || j.SavedBytes != 0 {
		return false
	}
	text, ok := j.Cancel.stdout(j)
	if !ok {
		return false
	}
	if out != nil {
		out["stdout"], out["exit_code"] = text, 0
		r := j.Cancel
		switch {
		case r.Checksum != nil:
			out["sha256"], out["size"] = r.Checksum.SHA256, r.Checksum.Bytes
		case r.Unpacked != nil:
			out["path"], out["files"], out["size"] = r.Unpacked.Path, r.Unpacked.Files, r.Unpacked.Bytes
		case r.Frame != nil:
			out["path"] = r.Frame.Path
		case r.Output != nil:
			out["path"], out["size"] = r.Output.Path, r.Output.Bytes
		}
	}
	return true
}
