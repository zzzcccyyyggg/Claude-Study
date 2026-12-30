package wxbridge

import (
	"encoding/json"
	"strings"
	"time"
)

// CalibrationStatus describes the last screen after a successful calibration.
// StartRequested records how the desktop would act. No watcher is launched.
type CalibrationStatus struct {
	StartRequested bool       `json:"start_requested"`
	Wait           StatusWait `json:"wait"`
	Text           string     `json:"text"`
}

// FinishCalibration uses s.Status before the hypothetical start and samples
// after it. When the wait expires, the final read can still see a write
// exactly on the deadline. The receiver and caller's samples stay unchanged.
func (s StatusSample) FinishCalibration(now time.Time, samples []json.RawMessage) CalibrationStatus {
	var result CalibrationStatus
	var lines []string
	fresh := FreshStatus(s.Status, now, nil)
	state := peerString(connectionObject(s.Status)["state"])
	if !s.Off && (!fresh || state == "diag") {
		result.StartRequested = true
		if fresh {
			lines = append(lines, "等微信桥回来，等它报状态（最多 30 秒）……")
		} else {
			lines = append(lines, "微信桥没在跑，现在把它拉起来，等它报状态（最多 30 秒）……")
		}
		if len(samples) == 0 {
			samples = []json.RawMessage{s.Status}
		}
		result.Wait = WaitStarted(samples, now, int64(timingWall(now)), statusStartLimit)
		if !result.Wait.Started {
			lines = append(lines, "30 秒内没等到它报状态。下面是现在看到的：")
		}
		now = now.Add(time.Duration(result.Wait.Elapsed) * time.Second)
		s.Status = statusAt(samples, result.Wait.Elapsed)
		fresh = FreshStatus(s.Status, now, nil)
		state = peerString(connectionObject(s.Status)["state"])
	}
	if fresh && (state == "running" || state == "needs-calibration" || state == "starting") {
		lines = append(lines, "微信桥：在跑，半分钟内会用上新位置。之后主控发 /桥 应回状态")
	} else {
		lines = append(lines, s.Describe(now).Text)
	}
	lines = append(lines, "这个窗口可以关掉了")
	result.Text = strings.Join(lines, "\n")
	return result
}
