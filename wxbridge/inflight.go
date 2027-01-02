package wxbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"wscompute/orca"
)

// InflightMark retains the selected route, integer wall time and a short
// sanitized preview. The caller owns the separate deduplication ID.
type InflightMark struct {
	Peer   string `json:"peer"`
	Sender string `json:"sender,omitempty"`
	Group  bool   `json:"group,omitempty"`
	T      int64  `json:"t"`
	Text   string `json:"text"`
}

// To is empty when there is no eligible private recipient. Problem may
// still be set in that case. Reset requests another screen observation.
type InflightNotice struct {
	Peer, Sender, To, Kind, Problem, Text string
	Group, Reset                          bool
}

const inflightStale = 24 * time.Hour

var inflightAssignment = regexp.MustCompile(`(?i)(?:["']?(?:pass(?:word|wd|phrase)|pwd|credential|token|secret|(?:api|access|private)[_ -]?key|密码|口令|令牌|密钥|秘钥)["']?\s*[:：=是为]|bearer\s+)`)

func inflightSensitive(s string) bool {
	return !utf8.ValidString(s) || inflightAssignment.MatchString(s) || orca.ScreenSensitive(s) || SensitiveAttachmentText([]byte(s))
}

// InflightGist follows Python's whitespace splitting and 20-code-point
// limit. Screen the entire input before truncating a preview.
func InflightGist(text string) string {
	if len(text) > 128<<10 || inflightSensitive(text) {
		return ""
	}
	s := strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || 0x1c <= r && r <= 0x1f
	}), " ")
	if strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || 0x202a <= r && r <= 0x202e || 0x2066 <= r && r <= 0x2069
	}) >= 0 || s != text && inflightSensitive(s) {
		return ""
	}
	n := 0
	for i := range s {
		if n == 20 {
			return s[:i] + "…"
		}
		n++
	}
	return s
}

func validInflightID(id string) bool { return validLabel(id) && !inflightSensitive(id) }

// Never reinterpret a removed group as a private peer with the same name.
func (b *Bridge) inflightRoute(m InflightMark) *route {
	for _, p := range b.routes {
		if p.name != m.Peer || p.group() != m.Group {
			continue
		}
		if p.group() {
			if m.Sender == "" || len(m.Sender) > 256 || p.self == m.Sender || p.members[fold(m.Sender)] != m.Sender || inflightSensitive(m.Sender) {
				return nil
			}
		} else if m.Sender != "" {
			return nil
		}
		if inflightSensitive(p.name) {
			return nil
		}
		return p
	}
	return nil
}

// MarkInflight prepares a record before committing a newly observed left
// bubble. It does not consume an ID, route a request or change a baseline.
func (b *Bridge) MarkInflight(now time.Time, e Event) (InflightMark, bool) {
	if e.mixedFetch() || e.Side != "L" || !validInflightID(e.ID) || len(e.Sender) > 256 || len(e.Title) > 1024 ||
		!e.ValidTextEvidence() ||
		e.Text != "" && (e.OCR != "" || e.Copied != "" || e.Notified != "" || e.Attachment != nil) {
		return InflightMark{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.selected(e.Title)
	if p == nil || b.channelHeld(p) || b.blocked || b.connectionBlocked || slices.Contains(p.seen, e.ID) {
		return InflightMark{}, false
	}
	m := InflightMark{Peer: p.name, Sender: e.Sender, Group: p.group(), T: now.Unix()}
	if b.inflightRoute(m) == nil {
		return InflightMark{}, false
	}
	if m.T < 0 && now.Nanosecond() != 0 {
		m.T++
	} // int(wall) truncates toward zero.
	if !e.hasFile() && !e.Media && !inflightSensitive(e.Copied) && !inflightSensitive(e.Notified) && (e.RetryCopy == nil || !inflightSensitive(*e.RetryCopy)) {
		text := e.Text
		if text == "" {
			text = e.OCR
		}
		m.Text = InflightGist(text)
	}
	return m, true
}

// ConsumeInflight records only that an interrupted bubble has been seen.
// It must not run the message, trigger a command or change routing.
func (b *Bridge) ConsumeInflight(m InflightMark, id string) bool {
	if !validInflightID(id) || InflightGist(m.Text) != m.Text {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.inflightRoute(m)
	if p == nil || b.blocked || b.connectionBlocked || slices.Contains(p.seen, id) {
		return false
	}
	if len(p.seen) >= 50 {
		p.seen = p.seen[1:]
	}
	p.seen = append(p.seen, id)
	return true
}

func inflightExpired(now time.Time, t int64) bool {
	return float64(now.Unix())+float64(now.Nanosecond())/1e9-float64(t) > inflightStale.Seconds()
}

// The owner must retire stale, revoked and delivered marks after recovery.
func (b *Bridge) RecoverInflight(now time.Time, m InflightMark) InflightNotice {
	if inflightExpired(now, m.T) {
		return InflightNotice{}
	}
	return b.inflightNotice(m, "restarted", "notice", restartText(m.Group, InflightGist(m.Text)))
}

const restartTail = "时意外停了（多半是通讯区内存不够，被系统停掉了），已经重新起来。这条可能没有转给智能体，需要的话请重发"

func restartText(group bool, gist string) string {
	what := "一条消息"
	if gist != "" {
		what = "「" + gist + "」"
	}
	whose := "你的"
	if group {
		whose = "群里的"
	}
	return "微信桥处理" + whose + what + restartTail
}

// RecoverInflightJSON reads the earlier per-conversation {t,text} format.
// Supply the authorized identity separately from the marker.
func (b *Bridge) RecoverInflightJSON(now time.Time, peer, sender string, group bool, raw []byte) InflightNotice {
	t, text, ok := decodeInflightJSON(raw, false)
	if !ok {
		return InflightNotice{}
	}
	m := InflightMark{Peer: peer, Sender: sender, Group: group, T: t, Text: text}
	return b.RecoverInflight(now, m)
}

// CurrentInflightGist checks an old two-field marker for a status observation
// only. It neither supplies a sender nor grants permission to issue a notice.
func CurrentInflightGist(now time.Time, raw []byte) bool {
	_, ok := savedInflightGist(now, raw)
	return ok
}

func savedInflightGist(now time.Time, raw []byte) (string, bool) {
	t, text, ok := decodeInflightJSON(raw, true)
	return text, ok && !inflightExpired(now, t) && validSavedGist(text)
}

func validSavedGist(text string) bool {
	return !strings.ContainsRune(text, utf8.RuneError) && InflightGist(text) == text
}

// SavedGroupRestart renders only the private restart warning for a verified
// original group directory. The caller must verify the saved roster and both
// slot owners. No sender is available for a turn, command or group message.
func (b *Bridge) SavedGroupRestart(now time.Time, group string, raw []byte) (to, text string) {
	gist, ok := savedInflightGist(now, raw)
	if !ok {
		return "", ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.admin == nil || b.holdPrivate || b.holdGroups || inflightSensitive(b.admin.name) || inflightSensitive(group) {
		return "", ""
	}
	for _, p := range b.routes {
		if p.group() && p.name == group {
			return b.admin.name, groupRestartText(group, gist)
		}
	}
	return "", ""
}

func groupRestartText(group, gist string) string {
	return "[群「" + group + "」] " + restartText(true, gist)
}

// ValidGroupRestartText accepts exactly a rendered restart notice, including
// the empty-preview variant. The index must independently authorize the route.
func ValidGroupRestartText(group, text string) bool {
	if group == "" || inflightSensitive(group) {
		return false
	}
	if text == groupRestartText(group, "") {
		return true
	}
	body, ok := strings.CutPrefix(text, "[群「"+group+"」] 微信桥处理群里的「")
	gist, end := strings.CutSuffix(body, "」"+restartTail)
	return ok && end && gist != "" && validSavedGist(gist) && text == groupRestartText(group, gist)
}

// decodeInflightJSON keeps recovery on the old two-field format while
// rejecting duplicate or unknown keys. A generic map would silently accept a
// later duplicate and make an unrelated field look like a valid marker.
func decodeInflightJSON(raw []byte, requireText bool) (int64, string, bool) {
	if len(raw) > 4096 || !utf8.Valid(raw) {
		return 0, "", false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return 0, "", false
	}
	seen := map[string]bool{}
	var t *int64
	var text string
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok || seen[name] || name != "t" && name != "text" {
			return 0, "", false
		}
		seen[name] = true
		switch name {
		case "t":
			if err := dec.Decode(&t); err != nil {
				return 0, "", false
			}
		case "text":
			var rawText json.RawMessage
			if err := dec.Decode(&rawText); err != nil || requireText && (len(rawText) == 0 || rawText[0] != '"') {
				return 0, "", false
			}
			// The original recovery reader ignored a malformed optional text
			// preview. Preserve that compatibility while still rejecting keys
			// outside the two-field record and duplicate keys.
			var candidate string
			if json.Unmarshal(rawText, &candidate) == nil {
				text = candidate
			}
		}
	}
	if tok, err = dec.Token(); err != nil || tok != json.Delim('}') {
		return 0, "", false
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) || t == nil || requireText && !seen["text"] {
		return 0, "", false
	}
	return *t, text, true
}

// InflightError is for a handled exception. Keep exception details and
// external diagnostic paths out of the notice.
func (b *Bridge) InflightError(m InflightMark) InflightNotice {
	return b.inflightNotice(m, "handle-error", "", "微信桥处理这条消息时出了意外，没有转给智能体，请重发。一直这样请发 /桥 看状态。")
}

func (b *Bridge) inflightNotice(m InflightMark, problem, kind, text string) InflightNotice {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.inflightRoute(m)
	if p == nil {
		return InflightNotice{}
	}
	n := InflightNotice{Peer: p.name, Sender: m.Sender, Group: m.Group, Problem: problem, Reset: problem == "handle-error"}
	to := p.name
	if m.Group {
		if b.admin == nil || b.holdPrivate || inflightSensitive(b.admin.name) {
			return n
		}
		to = b.admin.name
		text = "[群「" + p.name + "」] " + text
	}
	n.To, n.Kind, n.Text = to, kind, text
	return n
}
