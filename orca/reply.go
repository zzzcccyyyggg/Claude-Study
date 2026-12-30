package orca

import (
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const ReplyLimit = 1500
const ReplyParts = 3

func formatReply(text string, oldProcess bool) (shown, original string, withheld bool) {
	const held = "（答复可能包含敏感信息，已暂缓投递）"
	if ScreenSensitive(text) {
		return held, "", true
	}
	if oldProcess {
		shown = StripProcessV11(text)
	} else {
		shown = StripProcess(text)
	}
	if shown != text {
		if !oldProcess && ScreenSensitive(shown) {
			return held, "", true
		}
		original = text
	}
	return shown, original, false
}

// CompleteReply commits a direct answer through the same display and archive
// checks as a collected screen. Only a successful commit owns an archive copy.
func (t *Turn) CompleteReply(q *Bridge, id, text string) error {
	if t == nil || q == nil || !validText(text) || t.receipt.ID != "" && t.receipt.ID != id {
		return ErrInvalid
	}
	shown, original, withheld := formatReply(text, false)
	if err := q.Complete(id, shown); err != nil {
		return err
	}
	t.unabridged, t.withheld = original, withheld
	return nil
}

type replyVersion uint8

const (
	currentReply replyVersion = iota
	replyV11
	replyV5
	archivedV11
)

// Split formats Unicode text for the local outbox. A nonempty speaker is
// the group display name. The caller retains the full reply on overflow.
func Split(text, agent, speaker string) ([]string, bool) {
	return SplitWithLimits(text, agent, speaker, ReplyLimit, ReplyParts)
}

// SplitWithLimits uses the caller's character and part budgets. If a
// numbered prefix leaves no room for text the reply cannot be sent.
func SplitWithLimits(text, agent, speaker string, limit, maxParts int) ([]string, bool) {
	return splitReply(text, agent, speaker, limit, maxParts, currentReply)
}

// SplitArchived formats the original final segment only after the caller
// has saved the complete reply. The supplied name is a logical basename.
func SplitArchived(text, agent, speaker, name string) ([]string, bool) {
	parts, over := Split(text, agent, speaker)
	if !over {
		return parts, false
	}
	if !label(name) || name == "." || name == ".." || strings.ContainsAny(name, "/\\:") {
		// A caller without a safe archive name must not claim a saved file.
		return SplitV11(text, agent, speaker)
	}
	parts[len(parts)-1] += "（outbox/" + name + "）"
	return parts, true
}

// SplitArchivedV11 preserves the old whitespace and name rules on replay.
func SplitArchivedV11(text, agent, speaker, name string) ([]string, bool) {
	if !label(name) || strings.ContainsAny(name, "/\\") {
		return SplitV11(text, agent, speaker)
	}
	parts, over := splitReply(text, agent, speaker, ReplyLimit, ReplyParts, archivedV11)
	if over {
		parts[len(parts)-1] += "（outbox/" + name + "）"
	}
	return parts, over
}

// SplitV11 keeps pre-revision-12 messages byte-for-byte reproducible.
func SplitV11(text, agent, speaker string) ([]string, bool) {
	return splitReply(text, agent, speaker, ReplyLimit, ReplyParts, replyV11)
}

// SplitV5 reproduces the whitespace handling of previously saved replies.
func SplitV5(text, agent, speaker string) ([]string, bool) {
	return splitReply(text, agent, speaker, ReplyLimit, ReplyParts, replyV5)
}

func splitReply(text, agent, speaker string, limit, maxParts int, version replyVersion) ([]string, bool) {
	if limit <= 0 || maxParts <= 0 {
		return nil, true
	}
	space := replySpace
	if version != currentReply {
		space = unicode.IsSpace
	}
	text = strings.TrimFunc(strings.ToValidUTF8(text, "�"), space)
	if !label(agent) {
		agent = "agent"
	}
	if speaker != "" && !label(speaker) {
		speaker = "成员"
	}
	prefix := func(i, n int) string {
		if speaker != "" {
			if n == 0 {
				return speaker + "："
			}
			return fmt.Sprintf("%s（%d/%d）：", speaker, i, n)
		}
		if n == 0 {
			return "[" + agent + "] "
		}
		return fmt.Sprintf("[%s %d/%d] ", agent, i, n)
	}
	if text == "" {
		return []string{prefix(0, 0) + "（没有可读的答复）"}, false
	}
	size := utf8.RuneCountInString(text)
	if size+utf8.RuneCountInString(prefix(0, 0)) <= limit {
		return []string{prefix(0, 0) + text}, false
	}
	room := limit - utf8.RuneCountInString(prefix(maxParts, maxParts))
	if room <= 0 {
		return nil, true
	}
	parts := make([]string, 0, min(ReplyParts, maxParts))
	rest := []rune(text)
	for len(rest) > 0 && len(parts) < maxParts {
		if len(rest) <= room {
			parts = append(parts, string(rest))
			rest = nil
			break
		}
		cut := room
		natural := false
		page := string(rest[:room])
		for _, sep := range []string{"\n\n", "\n", "。", "！", "？", ". ", "；", " "} {
			index := strings.LastIndex(page, sep)
			if index < 0 {
				continue
			}
			start := utf8.RuneCountInString(page[:index])
			if start >= room/2 {
				cut = start + utf8.RuneCountInString(sep)
				natural = true
				break
			}
		}
		piece := string(rest[:cut])
		if version == replyV5 {
			piece = strings.TrimRight(piece, " \t\r\n")
		} else if natural {
			piece = strings.TrimRightFunc(piece, space)
		}
		parts = append(parts, piece)
		rest = rest[cut:]
		for (version == replyV5 || natural) && len(rest) > 0 && rest[0] == '\n' {
			rest = rest[1:]
		}
	}
	overflow := len(rest) > 0
	if overflow {
		if version == currentReply || version == archivedV11 {
			parts[len(parts)-1] = fmt.Sprintf("答复全文 %d 字，太长，上面是开头部分；全文存在通讯区里", size)
		} else {
			parts[len(parts)-1] = fmt.Sprintf("原回复共 %d 字，当前仅展示开头。", size)
		}
	}
	for i := range parts {
		parts[i] = prefix(i+1, len(parts)) + parts[i]
	}
	return parts, overflow
}

// Pacer is an optional owner-driven local simulation. It never sleeps or
// sends. A reservation succeeds only when Wait is zero.
type Pacer struct {
	mu        sync.Mutex
	sent      []time.Time
	gap       time.Duration
	perMinute int
}

// NewPacer allows a caller with its own clock to supply reply.py's optional
// arguments. The zero value of Pacer uses the deployed defaults.
func NewPacer(minGap time.Duration, perMinute int) (*Pacer, error) {
	if minGap < 0 || perMinute < 1 {
		return nil, ErrInvalid
	}
	return &Pacer{gap: minGap, perMinute: perMinute}, nil
}

func (p *Pacer) delay(now time.Time) time.Duration {
	gap, count := p.gap, p.perMinute
	if count == 0 {
		gap, count = 1500*time.Millisecond, 15
	}
	for len(p.sent) > 0 && now.Sub(p.sent[0]) >= time.Minute {
		p.sent = p.sent[1:]
	}
	n := len(p.sent)
	if n == 0 {
		return 0
	}
	d := p.sent[n-1].Add(gap).Sub(now)
	if n >= count {
		d = max(d, p.sent[0].Add(time.Minute).Sub(now))
	}
	return max(0, d)
}
func (p *Pacer) Wait(now time.Time) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.delay(now)
}

// Sent records an attempt already made by the caller. Reserve combines the
// wait test and accounting for callers that have not made the attempt yet.
func (p *Pacer) Sent(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, now)
}
func (p *Pacer) Reserve(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.delay(now) > 0 {
		return false
	}
	p.sent = append(p.sent, now)
	return true
}
