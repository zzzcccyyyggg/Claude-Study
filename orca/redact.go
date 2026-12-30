package orca

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const redactChineseLabel = `密码|口令|令牌|密钥|秘钥`

func redactWhitespace(r rune) bool { return unicode.IsSpace(r) || r >= 28 && r <= 31 }

// The original checks distinguish Python's Unicode whitespace and its
// case-insensitive ASCII letter ranges from literal ASCII token boundaries.
const (
	redactSpace    = `\x09-\x0d\x1c-\x20\x85\p{Z}`
	redactLeft     = `(?:^|[^a-zA-Z0-9])`
	redactKeyStart = `(?i)(?:^|[^a-z0-9İı])`
	redactSep      = `[` + redactSpace + `]*[:=][` + redactSpace + `]*`
)

var redactPrefixes = []struct {
	kind, hint string
	rx         *regexp.Regexp
}{
	{"private-key", "-----BEGIN ", regexp.MustCompile(`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----`)},
	{"token-sk", "sk-", regexp.MustCompile(redactLeft + `sk-[-\w]{16,}`)},
	{"token-github", "_", regexp.MustCompile(redactLeft + `(?:gh[pousr]_[a-zA-Z0-9]{20,}|github_pat_\w{20,})`)},
	{"token-slack", "xox", regexp.MustCompile(redactLeft + `xox[abposr]-[-a-zA-Z0-9]{10,}`)},
	{"token-aws", "A", regexp.MustCompile(redactLeft + `(?:AKIA|ASIA)[0-9A-Z]{16}(?:[^0-9A-Z]|$)`)},
	{"token-gitlab", "glpat-", regexp.MustCompile(redactLeft + `glpat-[-\w]{20,}`)},
	{"token-google", "AIza", regexp.MustCompile(redactLeft + `AIza[-\w]{35}`)},
	{"token-jwt", "eyJ", regexp.MustCompile(redactLeft + `eyJ[-\w]{8,}\.eyJ[-\w]{8,}\.[-\w]{8,}`)},
	{"orca-pairing", "://", regexp.MustCompile(`(?i)orca://[^` + redactSpace + `]+`)},
}

var (
	redactPassword = regexp.MustCompile(redactKeyStart + `(?:password|passwd|pwd|passphrase)` + redactSep)
	redactToken    = regexp.MustCompile(redactKeyStart + `(?:token|secret|(?:ap[iİı]|access|pr[iİı]vate)[_-]?key|cl[iİı]ent[_-]?secret)` + redactSep)
	redactChinese  = regexp.MustCompile(`(?:` + redactChineseLabel + `)[` + redactSpace + `]*[是为:：=][` + redactSpace + `]*`)
	redactURL      = regexp.MustCompile(`(?i)[a-zİı][a-zİı0-9+.-]*://[^` + redactSpace + `/:@]+:[^` + redactSpace + `/@]{3,}@`)
)

// Test the lookahead on the value itself. Only a minimum length is needed.
// No matched bytes, offsets or counts of repeated substrings are retained.
func redactValue(value string, zh, token bool) bool {
	if value == "" || strings.ContainsAny(value[:1], "*<[{") || strings.HasPrefix(value, "...") {
		return false
	}
	if !zh && (value[0] == '$' || len(value) >= 4 && strings.EqualFold(value[:4], "xxxx")) {
		return false
	}
	need := 4
	if token {
		need = 8
		tail := strings.TrimLeftFunc(value, unicode.IsDigit)
		if len(tail) < len(value) {
			r, _ := utf8.DecodeRuneInString(tail)
			if tail == "" || redactWhitespace(r) || strings.ContainsRune("\"',;", r) {
				return false
			}
		}
	}
	for _, r := range value {
		if redactWhitespace(r) || strings.ContainsRune("\"'*", r) || zh && (r == '”' || r == '」') {
			return false
		}
		need--
		if need == 0 {
			return true
		}
	}
	return false
}

func redactAssigned(text string, rx *regexp.Regexp, zh, token bool) bool {
	for text != "" {
		p := rx.FindStringIndex(text)
		if p == nil {
			return false
		}
		text = text[p[1]:]
		// The leading quote is optional in the source regex. A Chinese
		// opening quote can itself count toward the four-character limit.
		r, n := utf8.DecodeRuneInString(text)
		if r == '"' || r == '\'' || zh && (r == '“' || r == '「') {
			if redactValue(text[n:], zh, token) {
				return true
			}
		}
		if redactValue(text, zh, token) {
			return true
		}
	}
	return false
}

// RedactFindings follows the original classifier. Each category appears
// once, in rule order. Empty findings alone do not authorize delivery.
func RedactFindings(text string) []string {
	if !MayContainSensitiveSyntax(text) {
		return []string{}
	}
	return redactFindingsFull(text)
}

func redactFindingsFull(text string) []string {
	out := []string{}
	for _, rule := range redactPrefixes {
		if strings.Contains(text, rule.hint) && rule.rx.MatchString(text) {
			out = append(out, rule.kind)
		}
	}
	if strings.ContainsAny(text, ":=") && (redactAssigned(text, redactPassword, false, false) || redactAssigned(text, redactToken, false, true)) {
		out = append(out, "assignment")
	}
	if strings.ContainsAny(text, "是为:：=") && redactAssigned(text, redactChinese, true, false) {
		out = append(out, "assignment-zh")
	}
	if strings.Contains(text, "://") && redactURL.MatchString(text) {
		out = append(out, "url-credential")
	}
	return out
}
