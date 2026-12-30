package wxbridge

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// OCRConfidence contains no text. Similarity uses the longer normalized
// input as its denominator. Accuracy uses only the known reference.
type OCRConfidence struct {
	Distance   int     `json:"distance"`
	Similarity float64 `json:"similarity"`
	Accuracy   float64 `json:"accuracy"`
}

// MeasureOCR compares synthetic OCR evidence. These diagnostic scores do
// not select a conversation, authorize an actor or confirm a delivery.
func MeasureOCR(observed, truth string) (OCRConfidence, bool) {
	if len(observed) > 64<<10 || len(truth) > 64<<10 || !utf8.ValidString(observed) || !utf8.ValidString(truth) {
		return OCRConfidence{}, false
	}
	a, b := []rune(ComparisonText(observed)), []rune(ComparisonText(truth))
	n := max(len(a), len(b))
	if n > 4096 {
		return OCRConfidence{}, false
	}
	if n == 0 {
		return OCRConfidence{Similarity: 1, Accuracy: 1}, true
	}
	d := boundedEditDistance(a, b, n)
	score := OCRConfidence{Distance: d, Similarity: 1 - float64(d)/float64(n)}
	if len(b) != 0 {
		score.Accuracy = max(0, 1-float64(d)/float64(len(b)))
	}
	return score, true
}

// NameHint reproduces the older sliding-window diagnostic. Even "Me"
// can match "Ajoker" here. It must never participate in chat selection.
func NameHint(name, text string) bool {
	if len(name) > 256 || len(text) > 1024 || !utf8.ValidString(name) || !utf8.ValidString(text) {
		return false
	}
	want, got := ComparisonText(name), ComparisonText(text)
	if want == "" {
		return false
	}
	if strings.Contains(got, want) {
		return true
	}
	a, b := []rune(want), []rune(got)
	n := len(a)
	if n < 2 || n > 256 || len(b) > 1024 {
		return false
	}
	for i := 0; i+n <= len(b); i++ {
		if withinMessageDistance(b[i:i+n], a, max(1, n/3)) {
			return true
		}
	}
	return false
}

// Keep repeated lines but add a combined reading only if distinct.
// The surrounding punctuation of each line is removed independently.
func titlePieces(text string) groupPieces {
	parts := groupPieces{}
	for piece := range strings.SplitSeq(text, "\n") {
		if key := groupCore(piece); key != "" {
			parts = append(parts, key)
		}
	}
	if strings.Contains(text, "\n") {
		whole := groupCore(strings.ReplaceAll(text, "\n", " "))
		if whole != "" && !slices.Contains(parts, whole) {
			parts = append(parts, whole)
		}
	}
	return parts
}

// A group count on any line excludes the entire private title. A nested
// count is not permission to strip two suffixes from a group title.
func (b *Bridge) ocrCandidate(title string) *route {
	if len(title) > 1024 || !utf8.ValidString(title) {
		return nil
	}
	label, count := diagSplitTitle(title)
	if count != nil {
		if _, inner := diagSplitTitle(label); inner != nil {
			return nil
		}
		title = label
	}
	parts := titlePieces(title)
	if len(parts) == 0 {
		return nil
	}
	var exact, near *route
	var chosenKey string
	ambiguous := false
	for _, p := range b.routes {
		if p.group() != (count != nil) {
			continue
		}
		key := groupCore(p.name)
		if key == "" {
			continue
		}
		if exact != nil {
			// Legacy rosters can contain distinct spellings with the same
			// compatibility key. Do not choose between such identities.
			if chosenKey == key {
				return nil
			}
			continue
		}
		if slices.Contains(parts, key) {
			exact, chosenKey = p, key
		} else if parts.matches(key) {
			ambiguous = near != nil
			near = p
		}
	}
	if exact != nil {
		return exact
	}
	if ambiguous {
		return nil
	}
	return near
}

// same_name compares a full nickname, retaining emoji and punctuation.
// Never apply title tolerance to a sender. Selected chats continue to
// require the original configured spelling before entering the gate.
func (p *route) ocrSender(sender string) string {
	if p == nil || !p.group() {
		return sender
	}
	if len(sender) > 1024 || !utf8.ValidString(sender) {
		return ""
	}
	want := ComparisonText(sender)
	if want == "" {
		return ""
	}
	found := ""
	for _, name := range p.members {
		if ComparisonText(name) == want {
			if found != "" {
				return ""
			}
			found = name
		}
	}
	return found
}

func groupListHint(want, line string) bool {
	if want == "" || len(line) > 1024 || !utf8.ValidString(line) {
		return false
	}
	if diagPieces(line).matches(want) {
		return true
	}
	name, count := diagSplitTitle(titleLabel(line))
	return count != nil && diagPieces(name).matches(want)
}
