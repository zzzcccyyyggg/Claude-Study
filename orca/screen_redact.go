package orca

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Only category patterns are held in memory. No matched value is returned.
var (
	screenTokens = regexp.MustCompile(
		`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----|` +
			`(?i:orca://\S+|[a-z][a-z0-9+.-]*://[^\s/:@]+:[^\s/@]{3,}@)|` +
			`(?:^|[^a-zA-Z0-9])(?:` +
			`sk-[\w-]{16,}|gh[pousr]_[a-zA-Z0-9]{20,}|github_pat_\w{20,}|` +
			`xox[abposr]-[a-zA-Z0-9-]{10,}|(?:AKIA|ASIA)[0-9A-Z]{16}(?:[^0-9A-Z]|$)|` +
			`glpat-[\w-]{20,}|AIza[\w-]{35}|eyJ[\w-]{8,}\.eyJ[\w-]{8,}\.[\w-]{8,})`)
	screenAssignment   = regexp.MustCompile(`(?i)(password|passwd|pwd|passphrase|token|secret|api[_-]?key|access[_-]?key|private[_-]?key|client[_-]?secret)[\s\p{Z}]*[:=][\s\p{Z}]*["']?`)
	screenAssignmentZH = regexp.MustCompile(`(?:口令|密码|令牌|密钥|秘钥)[\s\p{Z}]*[是为:：=][\s\p{Z}]*["'“「]?`)
)

func asciiWord(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func looksAssigned(s string, zh, token bool) bool {
	if s == "" || strings.ContainsAny(s[:1], "*<[{") || strings.HasPrefix(s, "...") {
		return false
	}
	if !zh && (s[0] == '$' || len(s) >= 4 && strings.EqualFold(s[:4], "xxxx")) {
		return false
	}
	n := 4
	if token {
		n = 8
		// A token count, with optional punctuation, is not a credential.
		digits := strings.TrimLeftFunc(s, unicode.IsDigit)
		if len(digits) < len(s) {
			r, _ := utf8.DecodeRuneInString(digits)
			if digits == "" || unicode.IsSpace(r) || strings.ContainsRune("\"',;", r) {
				return false
			}
		}
	}
	for _, r := range s {
		if unicode.IsSpace(r) || strings.ContainsRune("\"'*", r) || zh && (r == '”' || r == '」') {
			return false
		}
		n--
		if n == 0 {
			return true
		}
	}
	return false
}

// ScreenSensitive checks the complete extracted text before process
// filtering, splitting or truncation. A match withholds the entire reply.
func ScreenSensitive(text string) bool {
	if screenTokens.MatchString(text) {
		return true
	}
	for _, m := range screenAssignment.FindAllStringSubmatchIndex(text, -1) {
		if m[0] > 0 && asciiWord(text[m[0]-1]) {
			continue
		}
		field := strings.ToLower(text[m[2]:m[3]])
		token := field != "pwd" && !strings.HasPrefix(field, "pass")
		if looksAssigned(text[m[1]:], false, token) {
			return true
		}
	}
	for _, m := range screenAssignmentZH.FindAllStringIndex(text, -1) {
		if looksAssigned(text[m[1]:], true, false) {
			return true
		}
	}
	// The reference also handles Unicode whitespace, labels and quoted
	// assignments. Token prefixes without an assignment are covered above.
	return strings.ContainsAny(text, ":=：是为") && len(RedactFindings(text)) != 0
}
