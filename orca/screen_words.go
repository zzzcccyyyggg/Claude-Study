package orca

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const activity = `(?:search(?:ed|ing) for|read(?:ing)?|list(?:ed|ing)|ran|running|wrote|writing|fetch(?:ed|ing)|did) \d+ [a-z]+(?: [a-z]+)?`

var (
	foldedActivity   = regexp.MustCompile(`(?i)^\s*` + activity + `(?:, ` + activity + `)*(?:…|\.{3})?\s*(?:\(ctrl\+o to expand\))?\s*$`)
	codexAction      = regexp.MustCompile(`^(?:Explor(?:ed|ing)$|Exited \(status -?\d+\)|(?:Edited|Added|Deleted|Editing|Adding|Deleting) .*\(\+\d+ -\d+\)$|(?:Browsing|Searching) the web$|Searched the web\b|Wait(?:ed|ing) for background terminal|Interacted with background terminal|Viewed [Ii]mage\b|Updated Plan$)`)
	codexInvocation  = regexp.MustCompile(`^(?:Ran|Running|Called|Calling) \S`)
	claudeInvocation = regexp.MustCompile(`^[A-Z][\p{L}\p{N}_ ]{0,40}\(`)
	screenHint       = regexp.MustCompile(`^\s*└\s*Tip: `)
)

func screenTool(title string, body []string, agent string) bool {
	title = strings.TrimSpace(title)
	if foldedActivity.MatchString(title) || agent != "claude" && codexAction.MatchString(title) {
		return true
	}
	// A sentence starting with "Ran" may be ordinary prose. It is a
	// command record only if it has an indented result in this section.
	codex := agent != "claude" && codexInvocation.MatchString(title)
	claude := agent != "codex" && claudeInvocation.MatchString(title)
	for _, s := range body {
		s = strings.TrimSpace(s)
		if codex && strings.HasPrefix(s, "└") || claude && strings.HasPrefix(s, "⎿") {
			return true
		}
	}
	return false
}
func screenIndent(line string) int { return len(line) - len(strings.TrimLeft(line, " ")) }

func appendScreenBody(out, lines []string, dedent bool) []string {
	hiddenIndent := -1
	for _, line := range lines {
		depth := screenIndent(line)
		if hiddenIndent >= 0 && depth > hiddenIndent && strings.TrimSpace(line) != "" {
			continue
		}
		hiddenIndent = -1
		if screenHint.MatchString(line) {
			hiddenIndent = depth
			continue
		}
		if line != "" && foldedActivity.MatchString(line) {
			continue
		}
		if dedent {
			line = strings.TrimPrefix(line, "  ")
		}
		out = append(out, line)
	}
	return out
}

func screenWords(lines []string, agent string) []string {
	var out []string
	for len(lines) > 0 {
		n := 1
		for n < len(lines) && (lines[n] == "" || screenIndent(lines[n]) > 0) {
			n++
		}
		segment := lines[:n]
		lines = lines[n:]
		head := segment[0]
		if agent != "claude" && strings.HasPrefix(head, "• ") || agent != "codex" && strings.HasPrefix(head, "● ") {
			_, title, _ := strings.Cut(head, " ")
			if screenTool(title, segment[1:], agent) {
				if len(out) > 0 && out[len(out)-1] != "" {
					out = append(out, "")
				}
				continue
			}
			out = append(out, title)
			out = appendScreenBody(out, segment[1:], true)
			continue
		}
		// A screen may start in the middle of an indented answer.
		out = appendScreenBody(out, segment, screenIndent(head) > 0)
	}
	return out
}

var (
	processTitle = regexp.MustCompile(`(?i)[ \t]*(?:[•●▪*-][ \t]*)?Generated[ \t]+Images?[ \t]*:\s*└`)
	processEnd   = regexp.MustCompile(`(?i)Saved[ \t]+to[ \t]*:[ \t]*file://\S*(?:\s+\S*?)?\.(?:png|jpe?g|webp|gif|bmp)\b[ \t]*`)
	processSaved = regexp.MustCompile(`(?im)^[ \t]*(?:└[ \t]*)?Saved[ \t]+to[ \t]*:[ \t]*file://\S*[ \t]*(?:\n|$)`)
	processBreak = regexp.MustCompile(`\n[ \t]*\n`)
	processGaps  = regexp.MustCompile(`\n[ \t]*\n(?:[ \t]*\n)+`)
)

// StripProcessV11 retains the old screen matching for stored events.
func StripProcessV11(s string) string {
	if !strings.Contains(s, "Generated") && !strings.Contains(s, "Saved") {
		return s
	}
	var b strings.Builder
	start, paragraphEnd, noMatchUntil := 0, 0, 0
	for _, span := range processTitle.FindAllStringIndex(s, -1) {
		if span[0] < start || span[1] <= noMatchUntil {
			continue
		}
		i := span[0]
		if i > 0 && asciiWord(s[i-1]) {
			if s[i] != ' ' && s[i] != '\t' {
				continue
			}
			i++
		}
		// Incomplete repeated headings share the same search window.
		// Never re-scan a paragraph suffix already known to lack a path.
		if span[1] > paragraphEnd {
			paragraphEnd = len(s)
			if split := processBreak.FindStringIndex(s[span[1]:]); split != nil {
				paragraphEnd = span[1] + split[0]
			}
		}
		hit := processEnd.FindStringIndex(s[span[1]:paragraphEnd])
		if hit == nil {
			noMatchUntil = paragraphEnd
			continue
		}
		b.WriteString(s[start:i])
		start = span[1] + hit[1]
	}
	b.WriteString(s[start:])
	shown := processSaved.ReplaceAllString(b.String(), "")
	if shown == s {
		return s
	}
	shown = strings.TrimSpace(processGaps.ReplaceAllString(shown, "\n\n"))
	if shown == "" {
		return "（生成了图片，没有别的文字）"
	}
	return shown
}

// Python's Unicode \s includes four additional ASCII separators.
const replySpaces = `\p{Z}\t\n\v\f\r\x1c-\x1f\x85`

func replySpace(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f }

var (
	imageHeading = regexp.MustCompile(`(?i)Generated[ \t]+[iİı]mages?[ \t]*:[` + replySpaces + `]*└`)
	savedHeading = regexp.MustCompile(`(?i)Saved[ \t]+to[ \t]*:[ \t]*f[iİı]le://`)
	imageSuffix  = regexp.MustCompile(`(?i)\.(?:png|jpe?g|webp|g[iİı]f|bmp)`)
	savedLine    = regexp.MustCompile(`(?im)^[ \t]*(?:└[ \t]*)?` + savedHeading.String() + `[^` + replySpaces + `]*[ \t]*(?:\n|$)`)
)

// The negative lookbehind follows the optional indentation and precedes
// the optional bullet. A bullet attached to an English word stays visible.
func headingStart(s string, pos int) (int, bool) {
	wordBefore := func(i int) bool {
		r, _ := utf8.DecodeLastRuneInString(s[:i])
		return r < utf8.RuneSelf && asciiWord(byte(r)) || strings.ContainsRune("İıſK", r)
	}
	if wordBefore(pos) {
		return 0, false
	}
	i := len(strings.TrimRight(s[:pos], " \t"))
	if r, size := utf8.DecodeLastRuneInString(s[:i]); strings.ContainsRune("•●▪*-", r) && !wordBefore(i-size) {
		i = len(strings.TrimRight(s[:i-size], " \t"))
	}
	return i, true
}

// The URI can wrap once. The first run of non-space characters is
// greedy, the optional continuation is lazy. Python's \b recognizes
// Unicode letters and numbers after an image extension.
func imagePathEnd(s string) int {
	token := func(start int, first bool) (stop, match int) {
		stop = len(s)
		if i := strings.IndexFunc(s[start:], replySpace); i >= 0 {
			stop = start + i
		}
		for _, ext := range imageSuffix.FindAllStringIndex(s[start:stop], -1) {
			end := start + ext[1]
			r, _ := utf8.DecodeRuneInString(s[end:])
			if unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' {
				continue
			}
			match = end
			if first {
				break
			}
		}
		return stop, match
	}
	stop, end := token(0, false)
	if stop < len(s) {
		start := len(s) - len(strings.TrimLeftFunc(s[stop:], replySpace))
		if _, wrapped := token(start, true); wrapped > 0 {
			end = wrapped
		}
	}
	if end == 0 {
		return 0
	}
	return len(s) - len(strings.TrimLeft(s[end:], " \t"))
}

// StripProcess removes only complete generated-image blocks and standalone
// saved-file lines. It never resolves or opens a URI. Content screening
// and archive retention are performed by formatReply before delivery.
func StripProcess(s string) string {
	if !strings.Contains(s, "Generated") && !strings.Contains(s, "Saved") {
		return s
	}
	var out strings.Builder
	paths := savedHeading.FindAllStringIndex(s, -1)
	offset, paragraphEnd := 0, 0
	for _, m := range imageHeading.FindAllStringIndex(s, -1) {
		if m[0] < offset || len(paths) == 0 {
			continue
		}
		start, ok := headingStart(s[offset:], m[0]-offset)
		if !ok {
			continue
		}
		if m[1] > paragraphEnd {
			paragraphEnd = len(s)
			if split := processBreak.FindStringIndex(s[m[1]:]); split != nil {
				paragraphEnd = m[1] + split[0]
			}
		}
		// Consume every candidate at most once, even for many repeated
		// incomplete headings in the same paragraph.
		for len(paths) != 0 && paths[0][0] < paragraphEnd {
			p := paths[0]
			paths = paths[1:]
			if p[0] < m[1] {
				continue
			}
			if n := imagePathEnd(s[p[1]:]); n != 0 {
				out.WriteString(s[offset : offset+start])
				offset = p[1] + n
				break
			}
		}
	}
	if offset > 0 {
		out.WriteString(s[offset:])
	} else if !savedLine.MatchString(s) {
		return s
	} else {
		out.WriteString(s)
	}
	shown := savedLine.ReplaceAllString(out.String(), "")
	shown = strings.TrimFunc(processGaps.ReplaceAllString(shown, "\n\n"), replySpace)
	if shown == "" {
		return "（生成了图片，没有别的文字）"
	}
	return shown
}

func stripScreenProcess(s string) string { return StripProcess(s) }
