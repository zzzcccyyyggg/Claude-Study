package wxbridge

import (
	"strings"
	"unicode"
)

// NestedMissingLabel is display-only metadata about an absent file. Never
// feed it into a directory listing, a transfer, a receipt or a staged path.
// Keep existing private-name filters on each segment as well as the whole.
func NestedMissingLabel(name string) bool {
	if len(name) > 200 || !strings.Contains(name, "/") || RedactSensitive(name) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if !nativeSafeName(part) || strings.TrimSpace(part) != part || RedactSensitive(part) {
			return false
		}
		for _, r := range part {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) && !strings.ContainsRune(" ._+-", r) {
				return false
			}
		}
	}
	dot := strings.LastIndexByte(name, '.')
	if dot <= strings.LastIndexByte(name, '/')+1 || len(name)-dot-1 < 1 || len(name)-dot-1 > 8 {
		return false
	}
	for _, b := range []byte(name[dot+1:]) {
		if !asciiOutputAlnum(b) {
			return false
		}
	}
	return true
}

// Return the exclusive end of the token for an out/ reference containing
// another separator. This is independent of whether it is safe to display.
func nestedOutputEnd(text string, pos int) int {
	token := text[pos+4:]
	if stop := strings.IndexFunc(token, func(r rune) bool {
		return outputSpace(r) || strings.ContainsRune("()[]<>\"'`，。、；：！？（）「」『』《》,;!?", r)
	}); stop >= 0 {
		token = token[:stop]
	}
	decoded, _ := unquoteOutput(token, false)
	if strings.ContainsAny(decoded, "/\\") {
		return pos + 4 + len(token)
	}
	return pos
}
