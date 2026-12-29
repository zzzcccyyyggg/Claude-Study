package orca

import (
	"regexp"
	"strings"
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

// Remove generation metadata only when a complete block has a matching
// local image path. Missing fields are left alone. No URI is dereferenced.
func stripScreenProcess(s string) string {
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
