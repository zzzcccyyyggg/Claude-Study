package wxbridge

import (
	"errors"
	"time"
)

const (
	DrainTries     = 2
	DrainGap       = 1500 * time.Millisecond
	DrainPerMinute = 15
)

// DrainPacer belongs to a single bridge, shared across all recipients,
// kinds and parts. The owning event loop serializes Step calls. It is
// safe to copy by value to model a tentative change without committing it.
type DrainPacer struct {
	attempts [DrainPerMinute]time.Time
	used     int
}

// Next returns the earliest available attempt, or now if already eligible.
// It is a read-only query, including at the exact 60-second boundary.
func (p *DrainPacer) Next(now time.Time) time.Time {
	eligible := now
	if p.used > 0 {
		if t := p.attempts[p.used-1].Add(DrainGap); t.After(eligible) {
			eligible = t
		}
	}
	if p.used == DrainPerMinute {
		if t := p.attempts[0].Add(time.Minute); t.After(eligible) {
			eligible = t
		}
	}
	return eligible
}

func (p *DrainPacer) charge(now time.Time) {
	// At most fifteen attempts can ever be relevant. Next ensures that
	// the oldest slot has expired before a sixteenth attempt enters.
	if p.used == DrainPerMinute {
		copy(p.attempts[:], p.attempts[1:])
		p.used--
	}
	p.attempts[p.used] = now
	p.used++
}

// DrainResult describes one queue entry, i.e. one text segment or one
// file, never an entire multi-part reply. It contains no payload or path.
type DrainResult struct {
	Kind       string    `json:"kind,omitempty"`
	Status     string    `json:"status"`
	Reason     string    `json:"reason"`
	Failures   int       `json:"failures"`
	Note       string    `json:"note,omitempty"`
	Done       bool      `json:"done"`
	Retry      bool      `json:"retry,omitempty"`
	KeepText   bool      `json:"keep_text,omitempty"`
	Notice     bool      `json:"notice,omitempty"`
	DropStaged bool      `json:"drop_staged,omitempty"`
	Paced      bool      `json:"paced,omitempty"`
	Next       time.Time `json:"next"`
}

var errDrain = errors.New("invalid synthetic delivery observation")

// Step consumes one synthetic observation only if the bridge is eligible.
// The caller must separately check both the exact destination and grants.
// No file or message is sent, deleted, stored or acknowledged here.
func (p *DrainPacer) Step(now time.Time, kind, observed string, failures int) (DrainResult, error) {
	return p.StepWhen(now, "running", false, kind, observed, failures)
}

// StepWhen models the outer bridge state gate. An empty kind and empty
// observation together mean there is no item at the front of the queue.
func (p *DrainPacer) StepWhen(now time.Time, state string, paused bool, kind, observed string, failures int) (DrainResult, error) {
	if failures < 0 || failures >= DrainTries {
		return DrainResult{}, errDrain
	}
	d := DrainResult{Kind: kind, Status: "wait", Failures: failures, Next: p.Next(now)}
	switch {
	case paused || state == "paused":
		d.Reason = "paused"
		return d, nil
	case state != "running" && state != "not-ready":
		d.Reason = "inactive"
		return d, nil
	case kind == "" && observed == "":
		d.Reason = "empty"
		return d, nil
	}
	switch kind {
	case "text", "file", "notice", "ack":
	default:
		return DrainResult{}, errDrain
	}
	file := kind == "file"
	switch observed {
	case "sent", "unsure", "failed", "error", "switch", "not-pasted", "not-sent", "no-recipient", "not-listed":
	case "missing":
		if !file {
			return DrainResult{}, errDrain
		}
	default:
		return DrainResult{}, errDrain
	}
	if d.Next.After(now) {
		d.Reason = "paced"
		return d, nil
	}
	d.Reason = observed
	if observed == "no-recipient" || observed == "not-listed" {
		// Rejection precedes any attempt and leaves the shared counter alone.
		d.Status, d.Note, d.Done = "dropped", "send-dropped", true
		return d, nil
	}

	// File attempts are charged before checking the staged data. Text
	// attempts are charged only after the interface returns an observation.
	if observed != "switch" && (file || observed != "error") {
		p.charge(now)
		d.Paced, d.Next = true, p.Next(now)
	}
	switch observed {
	case "sent":
		d.Status = "sent"
	case "unsure":
		d.Status, d.Note = "unsure", "send-unsure"
		d.Notice = file
	default:
		d.Failures++
		if d.Failures < DrainTries && observed != "missing" {
			d.Status, d.Retry = "retry", true
			return d, nil
		}
		d.Status, d.Note = "failed", "send-failed"
		d.KeepText = kind == "text"
		d.Notice = file || d.KeepText
	}
	d.Done, d.DropStaged, d.Failures = true, file, 0
	return d, nil
}

func (d DrainResult) problem() string {
	switch d.Reason {
	case "switch":
		return "切不到这个对话"
	case "error":
		return "发的时候微信桥出了意外"
	case "not-pasted":
		return "粘贴不进微信的输入框"
	case "not-sent":
		return "粘进了输入框，但按回车、点「发送」都没发出去，已经从输入框里清掉了"
	}
	if d.Kind == "file" {
		return "粘贴不进输入框，或者切不到这个对话"
	}
	return "微信界面没反应"
}

// NoticeText never echoes a failed text segment or claims it was written
// to disk. The queue owner decides how to retain KeepText. Pass only the
// authorized filename for file notifications. A notice never spawns one.
func (d DrainResult) NoticeText(name string) string {
	if !d.Notice {
		return ""
	}
	if d.Kind == "text" {
		return "有一条答复发到微信时没能确认发出去（" + d.problem() + "）。发 /桥 看微信桥的状态"
	}
	if d.Kind != "file" {
		return ""
	}
	if !safeOutputName(name) || heldName(name) || SensitiveAttachmentText([]byte(name)) {
		return "文件没能确认发出去。请发 /取 查看可领取的文件"
	}
	prefix := "文件「" + name + "」"
	switch d.Reason {
	case "unsure":
		return prefix + "不确定发出去没有（微信界面没确认）。没收到的话发 /取 " + name
	case "missing":
		return prefix + "在通讯区的暂存不见了，没有发。发 /取 " + name + " 再取一次"
	case "error":
		return prefix + "发的时候微信桥出了意外，没有发。稍后发 /取 " + name + " 再试"
	}
	return prefix + "没能发到微信（" + d.problem() + "）。稍后发 /取 " + name + " 再试"
}
