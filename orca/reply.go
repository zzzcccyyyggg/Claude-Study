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

// Split formats Unicode text for the local outbox. A nonempty speaker is
// the group display name. The caller retains the full reply on overflow.
func Split(text, agent, speaker string) ([]string, bool) {
	return splitReply(text, agent, speaker, false, "")
}

// SplitArchived formats the original final segment only after the caller
// has saved the complete reply. The supplied name is a logical basename.
func SplitArchived(text, agent, speaker, name string) ([]string, bool) {
	if !label(name) || strings.ContainsAny(name, "/\\") {
		name = ""
	}
	return splitReply(text, agent, speaker, false, name)
}

// SplitV5 reproduces the whitespace handling of previously saved replies.
func SplitV5(text, agent, speaker string) ([]string, bool) {
	return splitReply(text, agent, speaker, true, "")
}

func splitReply(text, agent, speaker string, legacy bool, archive string) ([]string, bool) {
	text = strings.TrimSpace(strings.ToValidUTF8(text, "�"))
	if !label(agent) {
		agent = "agent"
	}
	if speaker != "" && !label(speaker) {
		speaker = "成员"
	}
	prefix := func(i, n int) string {
		if speaker != "" {
			if n == 1 {
				return speaker + "："
			}
			return fmt.Sprintf("%s（%d/%d）：", speaker, i, n)
		}
		if n == 1 {
			return "[" + agent + "] "
		}
		return fmt.Sprintf("[%s %d/%d] ", agent, i, n)
	}
	if text == "" {
		text = "（没有可读的答复）"
	}
	size := utf8.RuneCountInString(text)
	if size+utf8.RuneCountInString(prefix(1, 1)) <= ReplyLimit {
		return []string{prefix(1, 1) + text}, false
	}
	room := ReplyLimit - utf8.RuneCountInString(prefix(ReplyParts, ReplyParts))
	parts := make([]string, 0, ReplyParts)
	rest := []rune(text)
	for len(rest) > 0 && len(parts) < ReplyParts {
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
		if legacy {
			piece = strings.TrimRight(piece, " \t\r\n")
		} else if natural {
			piece = strings.TrimRightFunc(piece, unicode.IsSpace)
		}
		parts = append(parts, piece)
		rest = rest[cut:]
		for (legacy || natural) && len(rest) > 0 && rest[0] == '\n' {
			rest = rest[1:]
		}
	}
	overflow := len(rest) > 0
	if overflow {
		parts[len(parts)-1] = fmt.Sprintf("原回复共 %d 字，当前仅展示开头。", size)
		if archive != "" {
			parts[len(parts)-1] = fmt.Sprintf("答复全文 %d 字，太长，上面是开头部分；全文存在通讯区里（outbox/%s）", size, archive)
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
	mu   sync.Mutex
	sent []time.Time
}

func (p *Pacer) delay(now time.Time) time.Duration {
	for len(p.sent) > 0 && now.Sub(p.sent[0]) >= time.Minute {
		p.sent = p.sent[1:]
	}
	n := len(p.sent)
	if n == 0 {
		return 0
	}
	d := 1500*time.Millisecond - now.Sub(p.sent[n-1])
	if n >= 15 {
		d = max(d, time.Minute-now.Sub(p.sent[0]))
	}
	return max(0, d)
}
func (p *Pacer) Wait(now time.Time) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.delay(now)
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
