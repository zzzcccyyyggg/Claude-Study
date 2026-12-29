package wxbridge

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// ChatRow contains only the observation used to align successive chat views.
type ChatRow struct {
	Side string `json:"side"`
	Text string `json:"text"`
}

// ChatCheck records the next observation in an already simulated sequence.
// Button means a button was found at the decision point after this check.
type ChatCheck struct {
	After   []ChatRow `json:"after"`
	Changed bool      `json:"changed,omitempty"`
	Cleared bool      `json:"cleared,omitempty"`
	Input   string    `json:"input,omitempty"`
	Button  bool      `json:"button,omitempty"`
}

type ChatEvidence struct {
	Title     string      `json:"title"`
	Before    []ChatRow   `json:"before"`
	Checks    []ChatCheck `json:"checks"`
	NotPasted bool        `json:"not_pasted,omitempty"`
}

type ChatDecision struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
}

var errChatEvidence = errors.New("invalid chat observation")

func validChatRows(rows []ChatRow) bool {
	if len(rows) > 50 {
		return false
	}
	budget := 128 << 10
	for _, r := range rows {
		if (r.Side != "L" && r.Side != "R") || len(r.Text) > budget || !utf8.ValidString(r.Text) {
			return false
		}
		budget -= len(r.Text)
	}
	return true
}

func chatHistory(rows []ChatRow) []bubble {
	list := make([]bubble, len(rows))
	for i, r := range rows {
		list[i] = bubble{r.Side, r.Text}
	}
	return list
}

func chatComparison(s string) string { return ComparisonText(s) }

func (m comparisonMode) inputContents(raw string) string {
	var out strings.Builder
	for _, line := range strings.Split(raw, "\n") {
		word := m.text(line)
		switch word {
		case "send", "发送", "send(s)", "发送(s)":
		default:
			if m == currentComparison {
				// The observed lines are joined before the final lowercase
				// conversion. A line break need not end a Greek word.
				out.WriteString(line)
				out.WriteByte(' ')
			} else {
				out.WriteString(word)
			}
		}
	}
	if m == currentComparison {
		return m.text(out.String())
	}
	return out.String()
}

func (m comparisonMode) stillTyped(input, text string) bool {
	left, want := []rune(input), []rune(text)
	if len(left) == 0 || len(want) == 0 {
		return false
	}
	n := min(len(left), len(want))
	return m.similar(input, string(want[:n]), 50, false) || m.similar(input, string(want[len(want)-n:]), 50, false)
}

// A new right-side bubble after aligned history counts even if OCR is poor.
// Without overlap the last row needs a matching suffix or changed media.
func (m comparisonMode) observedReply(before []bubble, c ChatCheck, text string, media bool) bool {
	if len(c.After) == 0 {
		return false
	}
	if len(before) > 0 {
		how, cut := align(before, chatHistory(c.After), m.historyMatch())
		if how == "overlap" {
			for _, r := range c.After[cut:] {
				if r.Side == "R" {
					return true
				}
			}
			return false
		}
	}
	last := c.After[len(c.After)-1]
	if last.Side != "R" {
		return false
	}
	if media {
		return c.Changed
	}
	got := m.text(last.Text)
	if got == "" {
		return false
	}
	want := []rune(text)
	n := min(utf8.RuneCountInString(got), len(want))
	return m.similar(got, string(want[len(want)-n:]), 60, false)
}

// CheckDelivery classifies one synthetic outgoing text segment or attachment.
// It never acknowledges a queue entry or attempts delivery. A pending result
// means the caller supplied only a prefix of the required observations.
func (b *Bridge) CheckDelivery(peer, text string, media bool, evidence ChatEvidence) (ChatDecision, error) {
	if !validLabel(peer) || len(text) > 128<<10 || !utf8.ValidString(text) || len(evidence.Title) > 1024 || !utf8.ValidString(evidence.Title) ||
		len(evidence.Checks) > 3 || !validChatRows(evidence.Before) || evidence.NotPasted && (!media || len(evidence.Checks) > 0) {
		return ChatDecision{}, errChatEvidence
	}
	for _, c := range evidence.Checks {
		if !validChatRows(c.After) || len(c.Input) > 128<<10 || !utf8.ValidString(c.Input) {
			return ChatDecision{}, errChatEvidence
		}
	}
	b.mu.Lock()
	mode := b.comparison
	route := b.selected(evidence.Title)
	match := route != nil && route.name == peer
	b.mu.Unlock()
	target := mode.text(text)
	if !media && target == "" {
		return ChatDecision{}, errChatEvidence
	}
	if !match {
		return ChatDecision{"failed", "wrong-chat"}, nil
	}
	if evidence.NotPasted {
		return ChatDecision{"failed", "not-pasted"}, nil
	}
	before := chatHistory(evidence.Before)
	checks := evidence.Checks
	if media {
		return mode.checkMedia(before, checks), nil
	}
	return mode.checkText(before, checks, target), nil
}

func (m comparisonMode) checkMedia(before []bubble, checks []ChatCheck) ChatDecision {
	for i, c := range checks {
		if c.Changed || c.Cleared {
			if m.observedReply(before, c, "", true) {
				return ChatDecision{"sent", "outgoing"}
			}
			if c.Changed && c.Cleared {
				return ChatDecision{"sent", "cleared-and-changed"}
			}
			if c.Cleared {
				return ChatDecision{"unsure", "cleared"}
			}
		}
		if i == 1 && !c.Button || i == 2 {
			return ChatDecision{"failed", "not-sent"}
		}
	}
	return ChatDecision{"pending", "more-checks"}
}

func (m comparisonMode) checkText(before []bubble, checks []ChatCheck, target string) ChatDecision {
	sent := ChatDecision{"sent", "outgoing"}
	pending := ChatDecision{"pending", "more-checks"}
	if len(checks) == 0 {
		return pending
	}
	if m.observedReply(before, checks[0], target, false) {
		return sent
	}
	if len(checks) < 2 {
		return pending
	}
	if m.observedReply(before, checks[1], target, false) {
		return sent
	}
	if m.inputContents(checks[0].Input) == "" {
		if checks[0].Changed {
			return ChatDecision{"unsure", "changed"}
		}
		if len(checks) < 3 {
			return pending
		}
		if m.observedReply(before, checks[2], target, false) {
			return sent
		}
		return ChatDecision{"unsure", "no-outgoing"}
	}
	left := m.inputContents(checks[1].Input)
	if left == "" {
		return ChatDecision{"unsure", "cleared"}
	}
	if checks[1].Button {
		if len(checks) < 3 {
			return pending
		}
		if m.observedReply(before, checks[2], target, false) {
			return sent
		}
		left = m.inputContents(checks[2].Input)
	}
	if m.stillTyped(left, target) {
		return ChatDecision{"failed", "not-sent"}
	}
	return ChatDecision{"unsure", "unmatched-input"}
}

func stillTyped(input, text string) bool { return currentComparison.stillTyped(input, text) }
