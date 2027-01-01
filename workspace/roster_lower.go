package workspace

import (
	"strings"
	"unicode"
)

// RosterNameKey matches the lower() comparison used in workspace_ctl/state.py
// and wxbridge_lib/run.py. Keep the original spelling in records and queues.
// Avoid OCR normalization, whitespace removal and full Unicode case folding.
func RosterNameKey(name string) string {
	// Unicode 15 has one expanding lowercase mapping and one contextual
	// mapping. For every other character the simple lowercase mapping works.
	if !strings.ContainsAny(name, "İΣ") {
		return strings.ToLower(name)
	}
	chars := []rune(name)
	var out strings.Builder
	out.Grow(len(name))
	for i, r := range chars {
		switch {
		case r == 'İ':
			out.WriteString("i\u0307")
		case r == 'Σ' && rosterCased(chars, i-1, -1) && !rosterCased(chars, i+1, 1):
			out.WriteRune('ς')
		default:
			out.WriteRune(unicode.ToLower(r))
		}
	}
	return out.String()
}

// Ignore Case_Ignorable characters before testing whether the first visible
// neighbor of sigma is Cased. The punctuation below covers the extra Unicode
// 15 Word_Break values MidLetter, MidNumLet and Single_Quote.
func rosterCased(chars []rune, index, step int) bool {
	for ; index >= 0 && index < len(chars); index += step {
		r := chars[index]
		if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf, unicode.Lm, unicode.Sk) ||
			strings.ContainsRune("'.:\u00b7\u0387\u055f\u05f4\u2018\u2019\u2024\u2027\ufe13\ufe52\ufe55\uff07\uff0e\uff1a", r) {
			continue
		}
		return unicode.In(r, unicode.Ll, unicode.Lu, unicode.Lt, unicode.Other_Lowercase, unicode.Other_Uppercase)
	}
	return false
}
