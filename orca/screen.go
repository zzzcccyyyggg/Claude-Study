package orca

import (
	"regexp"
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

// Echo matching is insensitive to case, spacing, invisible separators
// and full-width ASCII. Reply text itself never passes through this fold.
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
func screenEcho(s string) (string, bool) {
	s = strings.TrimSpace(screenLine(s))
	r, n := utf8.DecodeRuneInString(s)
	if strings.ContainsRune(">›❯$#", r) {
		return screenFold(s[n:]), true
	}
	return screenFold(s), false
}

func promptIndex(after []string, sent []string) int {
	key := ""
	for _, line := range sent {
		if strings.TrimSpace(line) != "" {
			chars := []rune(screenFold(line))
			key = string(chars[:min(40, len(chars))])
			break
		}
	}
	if key == "" {
		return -1
	}
	loose := -1
	for i := len(after) - 1; i >= 0; i-- {
		got, prompt := screenEcho(after[i])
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

func screenBody(before, after []string, sent string) []string {
	parts := strings.Split(sent, "\n")
	if i := promptIndex(after, parts); i >= 0 {
		body := after[i+1:]
		for _, line := range parts[1:] {
			if len(body) == 0 {
				break
			}
			if strings.TrimSpace(line) == "" {
				continue
			}
			got, _ := screenEcho(body[0])
			if got != screenFold(line) {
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
	var visible []string
	for _, line := range screenBody(before, after, sent) {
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
	text, _, _, ready = collectReply(before, after, sent, agent, elapsed)
	return text, ready
}

// Keep the pre-formatting copy only when it can change the archive.
// Sensitive screen contents must never be passed to an archive writer.
func collectReply(before, after []string, sent, agent string, elapsed time.Duration) (text, original string, withheld, ready bool) {
	text = ExtractScreen(before, after, sent, agent)
	if text == "" && elapsed < 30*time.Second {
		return "", "", false, false
	}
	if ScreenSensitive(text) {
		return "（答复可能包含敏感信息，已暂缓投递）", "", true, true
	}
	shown := stripScreenProcess(text)
	if shown != text {
		original = text
	}
	return shown, original, false, true
}
