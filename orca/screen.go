package orca

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A screen is a slice of already-decoded display lines. We never read
// from a terminal, interpret control sequences or produce keystrokes.
const screenTail = 15

var (
	claudeSign   = regexp.MustCompile(`(?i)shift\+tab to cycle|\?\s*for shortcuts|esc to interrupt`)
	codexSign    = regexp.MustCompile(`(?i)context left|esc to interrupt|ask codex to do anything|for agents\s*·|\?\s*for shortcuts`)
	needsHuman   = regexp.MustCompile(`(?i)do you trust|one you trust|trust (the files in )?this (folder|directory)|would you like to run|allow (this )?command|update available|do you want to (proceed|make this edit|create|run)|esc to cancel|enter to (confirm|select)`)
	claudeStatus = regexp.MustCompile(`(?i)^\s*([>❯]$|\?\s*for shortcuts|[⏵⏸]+\s|[✔✓]\s*update installed|(auto-accept edits|plan mode|bypass permissions)\b|context left|approaching .*limit)|shift\+tab to cycle|restart to apply|esc to interrupt|tokens?\b.*\b(remaining|used|context)`)
	codexStatus  = regexp.MustCompile(`^\s*›\s*(Ask Codex to do anything)?\s*$|^\s*\S.*\s·\s[~/]\S*|(?i)esc to interrupt|context left|for agents\s*·\s*\?\s*for shortcuts|\bf2 to view\b|^\s*((⏎|enter) (send|to send)|ctrl\+[a-z] |(─+\s*)?worked for\s*[<\d]|•?\s*working \(\d+s)`)
	busyLine     = regexp.MustCompile(`^\s*[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏✻✽✶✳✢·*]\s`)
	extraNL      = regexp.MustCompile(`\n{3,}`)
)

func screenTailMatches(lines []string, pattern *regexp.Regexp) bool {
	n := 0
	for i := len(lines) - 1; i >= 0 && n < screenTail; i-- {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		n++
		if pattern.MatchString(lines[i]) {
			return true
		}
	}
	return false
}

// ScreenLooksLikeAgent checks a known interface signature in the last
// fifteen non-blank lines. Unknown agents are never considered ready.
func ScreenLooksLikeAgent(agent string, lines []string) bool {
	switch agent {
	case "claude":
		return screenTailMatches(lines, claudeSign)
	case "codex":
		return screenTailMatches(lines, codexSign)
	}
	return false
}

// ScreenAsksHuman classifies waiting screens. It cannot grant a request.
func ScreenAsksHuman(lines []string) bool { return screenTailMatches(lines, needsHuman) }

const screenFrame = "─━│┃┌┐└┘├┤┬┴┼╭╮╯╰═║╔╗╚╝╠╣╦╩╬▌▐▀▄█░▒▓"

func screenLine(s string) string {
	s = strings.TrimRightFunc(s, unicode.IsSpace)
	if r, n := utf8.DecodeRuneInString(s); strings.ContainsRune(screenFrame, r) {
		s = s[n:]
		if r, n = utf8.DecodeRuneInString(s); unicode.IsSpace(r) {
			s = s[n:]
		}
	}
	if r, n := utf8.DecodeLastRuneInString(s); strings.ContainsRune(screenFrame, r) {
		s = s[:len(s)-n]
		if r, n = utf8.DecodeLastRuneInString(s); unicode.IsSpace(r) {
			s = s[:len(s)-n]
		}
	}
	return s
}

// Preserve the original offline key for older recordings and callers that
// have not supplied the bridge's common.squash equivalent.
func screenFold(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\u2060', '\ufeff':
			return -1
		}
		if unicode.IsSpace(r) {
			return -1
		}
		if r >= 0xff01 && r <= 0xff5e {
			r -= 0xfee0
		}
		return unicode.ToLower(r)
	}, s)
}
func screenEcho(s string, fold func(string) string) (string, bool) {
	s = strings.TrimSpace(screenLine(s))
	r, n := utf8.DecodeRuneInString(s)
	if strings.ContainsRune(">›❯$#", r) {
		return fold(s[n:]), true
	}
	return fold(s), false
}

func promptIndex(after []string, sent []string, fold func(string) string) int {
	key := ""
	for _, line := range sent {
		if strings.TrimSpace(line) != "" {
			chars := []rune(fold(line))
			key = string(chars[:min(40, len(chars))])
			break
		}
	}
	if key == "" {
		return -1
	}
	loose := -1
	for i := len(after) - 1; i >= 0; i-- {
		got, prompt := screenEcho(after[i], fold)
		if got == "" || !(strings.Contains(got, key) || utf8.RuneCountInString(got) >= 6 && strings.Contains(key, got)) {
			continue
		}
		// A short greeting may also occur verbatim in the answer.
		if prompt {
			return i
		}
		if loose < 0 {
			loose = i
		}
	}
	return loose
}

func screenBody(before, after []string, sent string, fold func(string) string) []string {
	parts := strings.Split(sent, "\n")
	if i := promptIndex(after, parts, fold); i >= 0 {
		body := after[i+1:]
		for _, line := range parts[1:] {
			if len(body) == 0 {
				break
			}
			if strings.TrimSpace(line) == "" {
				continue
			}
			got, _ := screenEcho(body[0], fold)
			if got != fold(line) {
				break
			}
			body = body[1:]
		}
		return body
	}
	// If the prompt scrolled off the screen, subtract occurrences rather
	// than distinct values. A repeated line can be part of a new reply.
	old := make(map[string]int, len(before))
	for _, line := range before {
		old[line]++
	}
	var body []string
	for _, line := range after {
		if old[line] > 0 {
			old[line]--
			continue
		}
		body = append(body, line)
	}
	return body
}

// ExtractScreen returns the raw answer for comparison. For forwarding a
// response, use CollectScreen so that the waiting and content checks run.
func ExtractScreen(before, after []string, sent, agent string) string {
	return screenText(screenBody(before, after, sent, screenFold), agent)
}

// The comparison key chooses a slice of the original screen. Never render
// the key itself. A different match can still yield the same reply if all
// the extra lines were UI chrome, so compare the extracted text as well.
func screenReply(before, after []string, sent, agent string, fold func(string) string) (string, bool) {
	previous := screenBody(before, after, sent, screenFold)
	if fold == nil {
		return screenText(previous, agent), false
	}
	body := screenBody(before, after, sent, fold)
	text := screenText(body, agent)
	return text, !slices.Equal(body, previous) && text != screenText(previous, agent)
}

func screenText(body []string, agent string) string {
	var visible []string
	for _, line := range body {
		line = screenLine(line)
		if strings.TrimSpace(line) == "" {
			if len(visible) > 0 && visible[len(visible)-1] != "" {
				visible = append(visible, "")
			}
			continue
		}
		if strings.Trim(line, screenFrame+" \t") == "" || busyLine.MatchString(line) ||
			agent != "codex" && claudeStatus.MatchString(line) ||
			agent != "claude" && codexStatus.MatchString(line) {
			continue
		}
		visible = append(visible, line)
	}
	joined := strings.Join(screenWords(visible, agent), "\n")
	return extraNL.ReplaceAllString(strings.Trim(joined, "\n"), "\n\n")
}

// CollectScreen consumes an idle observation. Empty screens get a grace
// period before Split supplies its no-answer text. It does not poll or sleep.
func CollectScreen(before, after []string, sent, agent string, elapsed time.Duration) (text string, ready bool) {
	text, _, _, ready = collectReply(ExtractScreen(before, after, sent, agent), elapsed, false)
	return text, ready
}

// Keep the pre-formatting copy only when it can change the archive.
// Sensitive screen contents must never be passed to an archive writer.
func collectReply(raw string, elapsed time.Duration, oldProcess bool) (text, original string, withheld, ready bool) {
	if raw == "" && elapsed < 30*time.Second {
		return "", "", false, false
	}
	text, original, withheld = formatReply(raw, oldProcess)
	return text, original, withheld, true
}
