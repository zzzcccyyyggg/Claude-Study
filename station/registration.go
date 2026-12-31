package station

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
)

// The connection epoch guards ownership. The nonce separates attempts,
// including retries of the same offer.
type registrationAttempt struct {
	nonce, fingerprint string
}

var registrationID = regexp.MustCompile("^qa-[0-9a-f]{16}$")

// Register emits a local fixture request. The operator adapter resolves
// a synthetic device name, never an uploaded public or private key.
func (p *PairPanel) Register(now time.Time, ui *VMUI, alias, fingerprint string) VMUIReply {
	if fingerprint == "" || (alias != "qa-device-1" && alias != "qa-device-2" && alias != "qa-device-3") {
		return uiError(400, "未知的模拟电脑")
	}
	if p.registration != nil || p.receipt == nil || !p.receipt.Pending || !registrationID.MatchString(p.staged.PairID) {
		return uiError(409, "没有可登记的配对申请")
	}
	if ui == nil || ui.Power == nil || ui.ConnectionEpoch() != p.revision || !now.Before(p.staged.Expires) {
		return p.finish(now, ui, p.staged.PairID, false, "network", "连接已变化")
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	p.registration = &registrationAttempt{nonce: hex.EncodeToString(nonce[:]), fingerprint: fingerprint}
	return uiJSON(map[string]any{"v": 1, "nonce": p.registration.nonce, "pub": alias,
		"pairId": strings.TrimPrefix(p.staged.PairID, "qa-")})
}

// A corrupt or late response leaves the current request pending. A timeout
// is a separate local transport event and never a reply from the service.
func (p *PairPanel) RegistrationResult(now time.Time, ui *VMUI, raw []byte, timeout bool) VMUIReply {
	a := p.registration
	if a == nil {
		return uiError(409, "没有正在处理的登记")
	}
	var nonce, fingerprint, code string
	var version int
	var ok *bool
	fields := map[string]any{"nonce": &nonce}
	if !timeout {
		fields["v"], fields["ok"], fields["fingerprint"], fields["code"] = &version, &ok, &fingerprint, &code
	}
	if !uiObject(raw, fields) || nonce == "" || (!timeout && (version != 1 || ok == nil || len(fields) != 1)) {
		return uiError(400, "登记结果格式不正确")
	}
	if nonce != a.nonce {
		return uiError(409, "登记结果与申请不符")
	}
	if timeout {
		return p.finish(now, ui, p.staged.PairID, false, "timeout", "等候登记结果超时")
	}
	if *ok {
		if fingerprint != a.fingerprint {
			return uiError(409, "登记结果与电脑不符")
		}
		return p.finish(now, ui, p.staged.PairID, true, "", "")
	}
	var msg string
	switch code {
	case "used":
		msg = "配对申请已使用或已作废"
	case "expired":
		msg = "配对文件已过期"
	case "invalid":
		msg = "电脑登记信息无效"
	case "unavailable":
		msg = "当前隔离区无法登记算力站"
	default:
		return uiError(400, "未知的登记结果")
	}
	return p.finish(now, ui, p.staged.PairID, false, code, msg)
}
