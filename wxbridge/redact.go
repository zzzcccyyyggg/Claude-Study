package wxbridge

import (
	"strings"
	"unicode/utf8"

	"wscompute/orca"
)

// RedactFindings returns only the distinct reference categories.
// The bridge and the assistant share one implementation.
func RedactFindings(text string) []string { return orca.RedactFindings(text) }

// RedactSensitive retains both existing offline guards in addition to the
// reference rules. It never substitutes a masked version of the input.
func RedactSensitive(text string) bool {
	return !utf8.ValidString(text) || SensitiveAttachmentText([]byte(text)) || orca.ScreenSensitive(text)
}

type RedactRequest struct {
	Texts []string     `json:"texts"`
	Files []Attachment `json:"files"`
}

// RedactDecision contains only fixed policy codes, never names or excerpts.
type RedactDecision struct {
	Findings []string `json:"findings"`
	Held     bool     `json:"held"`
	Reason   string   `json:"reason,omitempty"`
}

type RedactReport struct {
	Texts  []RedactDecision `json:"texts"`
	Files  []RedactDecision `json:"files"`
	Counts map[string]int   `json:"counts"`
	Held   int              `json:"held"`
}

func redactTextDecision(text string, previouslyHeld bool) RedactDecision {
	d := RedactDecision{Findings: RedactFindings(text)}
	if previouslyHeld || len(d.Findings) != 0 || orca.ScreenSensitive(text) {
		d.Held, d.Reason = true, "secret"
	}
	return d
}

// RedactAttachment respects the existing filename, type, size and text
// checks. Only an eligible text format is classified. This does not open
// archive members, stage a file or satisfy a confirmation requirement.
func RedactAttachment(f Attachment) RedactDecision {
	if !VisibleOutputName(f.Name) {
		return RedactDecision{[]string{}, true, "name"}
	}
	// The bounded diagnostic rejects oversized samples before inspection,
	// independently of the delivery guard's format-first reason.
	if len(f.Data) > 20<<20 {
		return RedactDecision{[]string{}, true, "too-big"}
	}
	_, reason, _ := checkOutput(f)
	if reason != "" && reason != "secret" {
		return RedactDecision{[]string{}, true, reason}
	}
	if !TextAttachmentExtension(f.Name[strings.LastIndexByte(f.Name, '.')+1:]) {
		return RedactDecision{Findings: []string{}}
	}
	text, ok := DecodeAttachmentText(f.Data)
	if !ok {
		return RedactDecision{[]string{}, true, "type"}
	}
	return redactTextDecision(string(text), reason == "secret")
}

// DiagnoseRedact counts distinct items per rule, not occurrences within
// an item. Refuse an invalid batch without returning a partial diagnosis.
func DiagnoseRedact(q RedactRequest) (RedactReport, error) {
	n := len(q.Texts) + len(q.Files)
	if n == 0 || n > 128 {
		return RedactReport{}, errSample
	}
	budget := 24 << 20
	for _, text := range q.Texts {
		if len(text) > 256<<10 || !utf8.ValidString(text) {
			return RedactReport{}, errSample
		}
		budget -= len(text)
	}
	for _, file := range q.Files {
		if len(file.Name) > budget || len(file.Data) > budget-len(file.Name) {
			return RedactReport{}, errSample
		}
		budget -= len(file.Data) + len(file.Name)
	}
	if budget < 0 {
		return RedactReport{}, errSample
	}
	r := RedactReport{Texts: []RedactDecision{}, Files: []RedactDecision{}, Counts: map[string]int{}}
	count := func(d RedactDecision) {
		if d.Held {
			r.Held++
		}
		for _, kind := range d.Findings {
			r.Counts[kind]++
		}
	}
	for _, text := range q.Texts {
		d := redactTextDecision(text, SensitiveAttachmentText([]byte(text)))
		r.Texts = append(r.Texts, d)
		count(d)
	}
	for _, file := range q.Files {
		d := RedactAttachment(file)
		r.Files = append(r.Files, d)
		count(d)
	}
	return r, nil
}
