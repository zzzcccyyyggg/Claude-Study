package wxbridge

import (
	"strings"
	"unicode/utf8"
)

// TextDecision retains the source of the evidence even when the visible
// contents happen to be equal. A retry consumes no message ID.
type TextDecision struct {
	Action string `json:"action"`
	Source string `json:"source"`
	Text   string `json:"text"`
	Auto   bool   `json:"auto"`
}

// CleanedText describes the message after media and quote handling.
type CleanedText struct {
	Status string `json:"status"`
	Text   string `json:"text"`
	Quoted bool   `json:"quoted"`
}

// NormalizeText keeps the original visible spacing. Convert line endings
// before deleting invisible characters so CR + ZWSP + LF stays two lines.
func NormalizeText(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\u2060', '\ufeff':
			return -1
		}
		return r
	}, s)
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimRightFunc(lines[i], outputSpace)
	}
	return strings.TrimLeftFunc(strings.TrimRight(strings.Join(lines, "\n"), "\n"), outputSpace)
}

// StripEmoji removes only recognized client labels. Ordinary brackets,
// literal emoji and case variants are part of the user's message.
func StripEmoji(s string) string { return emojiCodes.Replace(s) }

// DecideText applies the deployed source-selection rules to a candidate.
// This stage does not validate chat identity, media type or authorization.
func DecideText(ocr, copied, notified string, retried bool) TextDecision {
	o := NormalizeText(ocr)
	if c := NormalizeText(copied); c != "" {
		if sourceMatches(c, o) {
			return TextDecision{Action: "use", Source: "copy", Text: c, Auto: true}
		}
		if !retried {
			return TextDecision{Action: "retry", Source: "copy"}
		}
	}
	if n := NormalizeText(notified); n != "" && !strings.HasSuffix(n, "…") && !strings.HasSuffix(n, "...") &&
		!strings.HasSuffix(n, "⋯") && sourceMatches(n, o) {
		return TextDecision{Action: "use", Source: "notify", Text: n, Auto: true}
	}
	return TextDecision{Action: "use", Source: "ocr", Text: o}
}

func (b *Bridge) incomingText(e Event) (string, bool, bool) {
	if b.legacyMessages || b.comparison != currentComparison {
		return b.comparison.choose(e)
	}
	// Synthetic Text already represents matched sources. For a copied
	// block without visible OCR, the UI promotes its single source to OCR
	// so even a one-character copy cannot bypass confirmation.
	if e.Text != "" {
		return NormalizeText(e.OCR), true, false
	}
	if e.Copied != "" && NormalizeText(e.OCR) == "" {
		return NormalizeText(e.Copied), false, false
	}
	d := DecideText(e.OCR, e.Copied, e.Notified, e.Retried)
	if d.Action == "retry" && e.RetryCopy != nil {
		d = DecideText(e.OCR, *e.RetryCopy, e.Notified, true)
	}
	return d.Text, d.Auto, d.Action == "retry"
}

var messageSpaces = strings.NewReplacer("\u3000", " ", "\u00a0", " ", "\u2002", " ", "\u2003", " ", "\u2009", " ")

func normalizeBody(s string) string { return NormalizeText(messageSpaces.Replace(s)) }

// The length bound applies before stripping whitespace inside the brackets.
func isPlaceholder(s string) bool {
	if len(s) < 3 || s[0] != '[' || s[len(s)-1] != ']' {
		return false
	}
	name := s[1 : len(s)-1]
	return !strings.ContainsAny(name, "[]\n") && utf8.RuneCountInString(name) <= 12 &&
		placeholder.MatchString("["+strings.TrimFunc(name, outputSpace)+"]")
}

// CleanText applies the last quote divider and optionally includes its
// author-free text. Group callers always drop the quote before looking for @.
func CleanText(text string, inline bool) CleanedText {
	return cleanMessage(text, inline, false)
}

// SetLegacyMessages restores the incoming text and command semantics of
// stored events through revision 10. It is scoped to a single bridge.
func (b *Bridge) SetLegacyMessages(legacy bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.legacyMessages = legacy
}

// SetLegacyCopyEvidence restores the through-v34 handling of pixel-only
// bubbles and private media retries. Keep any unfinished copy across upgrade.
func (b *Bridge) SetLegacyCopyEvidence(legacy bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.legacyCopyEvidence = legacy
}

// ValidTextEvidence applies one budget across all observations of a bubble.
// A non-nil empty retry is a second attempt that produced no text. If
// the first copy was missing, RetryCopy is the supplied observation for
// that same bubble after the UI retried it.
func (e Event) ValidTextEvidence() bool {
	total := len(e.Text) + len(e.OCR) + len(e.Copied) + len(e.Notified)
	if total > 128<<10 || !utf8.ValidString(e.OCR) {
		return false
	}
	if e.RetryCopy != nil {
		if e.Text != "" || e.hasFile() || e.Retried || !utf8.ValidString(*e.RetryCopy) ||
			e.Copied == "" && !e.Media && NormalizeText(e.OCR) == "" {
			return false
		}
		total += len(*e.RetryCopy)
	}
	return total <= 128<<10 && utf8.ValidString(e.Text) &&
		utf8.ValidString(e.Copied) && utf8.ValidString(e.Notified)
}
