package wxbridge

import (
	"errors"
	"strings"
)

// PauseResult describes a local wxbridge pause invocation. Text includes
// the desktop prompt when applicable, without echoing the operator's answer.
type PauseResult struct {
	Code    int    `json:"code"`
	Text    string `json:"text"`
	Mode    string `json:"mode"`
	Changed bool   `json:"changed"`
}

const (
	pauseUsage  = "用法：wxbridge pause [on|off|status]（不带参数是切换）"
	pauseManual = "现在是：已暂停（人工模式）。微信桥只看不动。\n要恢复：再点一次这个图标，或执行  wxbridge pause off"
	pauseAuto   = "现在是：运行中。微信桥接着工作。\n要暂停：再点一次这个图标，或执行  wxbridge pause on"
)

func pauseStatus(mode string) string {
	if mode == "manual" {
		return pauseManual
	}
	return pauseAuto
}

// PauseConfirmed accepts only an explicit desktop confirmation. Callers
// can persist the decision without retaining the supplied input.
func PauseConfirmed(answer string) bool {
	switch outputLower(strings.TrimFunc(answer, outputSpace)) {
	case "y", "yes", "是", "好":
		return true
	}
	return false
}

// PauseRequest keeps the offline CLI and the in-memory controller on the
// same argument, confirmation and idempotence rules.
type PauseRequest struct {
	action string
	here   bool
}

func ParsePause(argv []string) (PauseRequest, error) {
	action, here, explicit := "toggle", false, false
	for _, arg := range argv {
		if arg == "--here" {
			here = true
			continue
		}
		if explicit {
			return PauseRequest{}, errors.New(pauseUsage)
		}
		switch arg {
		case "toggle", "on", "off", "status":
			action, explicit = arg, true
		default:
			return PauseRequest{}, errors.New(pauseUsage)
		}
	}
	return PauseRequest{action: action, here: here}, nil
}

// Prompt is empty for noninteractive commands, including pause --here on.
func (p PauseRequest) Prompt(mode string) string {
	if !p.here || p.action != "toggle" {
		return ""
	}
	want := "人工（微信桥只看不动，不收不发）"
	if mode == "manual" {
		want = "自动（微信桥接着自动收发）"
	}
	return pauseStatus(mode) + "\n\n要切到" + want + "吗？输入 y 再回车就切；直接关掉这个窗口就是不改：\n"
}

// Decide returns just the response after the optional prompt.
func (p PauseRequest) Decide(mode, answer string) PauseResult {
	r := PauseResult{Mode: mode}
	if p.action == "" || mode != "manual" && mode != "auto" {
		r.Code, r.Text = 2, pauseUsage
		return r
	}
	if p.here && p.action == "toggle" && !PauseConfirmed(answer) {
		unchanged := "微信桥照常自动工作。"
		if mode == "manual" {
			unchanged = "还是人工模式。"
		}
		r.Text = "没有改。" + unchanged + "这个窗口可以关掉了"
		return r
	}
	switch p.action {
	case "on":
		r.Mode = "manual"
	case "off":
		r.Mode = "auto"
	case "toggle":
		r.Mode = "manual"
		if mode == "manual" {
			r.Mode = "auto"
		}
	}
	r.Changed = r.Mode != mode
	r.Text = pauseStatus(r.Mode)
	return r
}

// PauseCommand takes only the arguments following "wxbridge pause".
// Local changes to the pause flag leave the last control sequence intact.
func (b *Bridge) PauseCommand(argv []string, answer string) PauseResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, err := ParsePause(argv)
	if err != nil {
		return PauseResult{Code: 2, Text: err.Error(), Mode: b.mode}
	}
	r := p.Decide(b.mode, answer)
	r.Text = p.Prompt(b.mode) + r.Text
	if r.Changed {
		b.setChatMode(r.Mode)
	}
	return r
}

// PendingMode reports whether an administrative sequence has yet to be
// applied. It never consumes the request, including sequence zero.
func (b *Bridge) PendingMode(seq uint64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pendingMode(seq)
}

func (b *Bridge) pendingMode(seq uint64) bool {
	return !b.haveSeq || seq > b.modeSeq
}

// ApplyModeRequest models the two writes made during a control poll.
// The pause flag is changed first. Only a successful sequence write
// consumes the request, so either failure can be retried on the next poll.
func (b *Bridge) ApplyModeRequest(mode string, seq uint64, fault string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if mode != "manual" && mode != "auto" || fault != "" && fault != "pause-error" && fault != "sequence-error" {
		return "invalid"
	}
	if !b.pendingMode(seq) {
		return "stale"
	}
	if fault == "pause-error" {
		return fault
	}
	b.setChatMode(mode)
	if fault == "sequence-error" {
		return fault
	}
	b.haveSeq, b.modeSeq = true, seq
	return "applied"
}
