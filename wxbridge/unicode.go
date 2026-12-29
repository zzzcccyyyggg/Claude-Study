package wxbridge

import (
	"encoding/base64"
	"encoding/binary"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// These are the Python reference's compatibility decompositions, canonical
// combining classes, non-excluded composition pairs, and lowercase mappings.
// Decode only the checked-in generated constant, never caller-supplied bytes.
type comparisonTables struct {
	decomp, lower map[rune]string
	class         map[rune]uint8
	pairs         map[uint64]rune
	context       []caseRange
}
type caseRange struct {
	lo, hi rune
	kind   uint8
}

var comparisonData = loadComparisonTables()

func loadComparisonTables() comparisonTables {
	raw, err := base64.StdEncoding.DecodeString(unicodeComparisonData)
	if err != nil {
		panic(err)
	}
	read := func() uint64 {
		v, n := binary.Uvarint(raw)
		if n <= 0 {
			panic("invalid generated Unicode data")
		}
		raw = raw[n:]
		return v
	}
	mapping := func() map[rune]string {
		n := int(read())
		m := make(map[rune]string, n)
		var cp rune
		for range n {
			cp += rune(read())
			size := int(read())
			m[cp] = string(raw[:size])
			raw = raw[size:]
		}
		return m
	}
	t := comparisonTables{decomp: mapping()}
	n := int(read())
	t.class = make(map[rune]uint8, n)
	var cp rune
	for range n {
		cp += rune(read())
		t.class[cp] = uint8(read())
	}
	n = int(read())
	t.pairs = make(map[uint64]rune, n)
	var key uint64
	for range n {
		key += read()
		t.pairs[key] = rune(read())
	}
	t.lower = mapping()
	t.context = make([]caseRange, int(read()))
	cp = 0
	for i := range t.context {
		cp += rune(read())
		t.context[i] = caseRange{cp, rune(read()), uint8(read())}
	}
	if len(raw) != 0 {
		panic("trailing generated Unicode data")
	}
	return t
}

const (
	hangulBase    = 0xac00
	jamoL         = 0x1100
	jamoV         = 0x1161
	jamoT         = 0x11a7
	syllablesPerL = 21 * 28
	hangulCount   = 19 * syllablesPerL
)

// Hangul is algorithmic. Other decompositions are fully expanded by the
// generator. Reorder combining marks across input character boundaries.
func (t *comparisonTables) nfkc(text string) []rune {
	chars := make([]rune, 0, utf8.RuneCountInString(text))
	for _, r := range text {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\u2060', '\ufeff':
			continue
		}
		if d := r - hangulBase; d >= 0 && d < hangulCount {
			chars = append(chars, jamoL+d/syllablesPerL, jamoV+(d%syllablesPerL)/28)
			if tail := d % 28; tail != 0 {
				chars = append(chars, jamoT+tail)
			}
		} else if v := t.decomp[r]; v != "" {
			for _, c := range v {
				chars = append(chars, c)
			}
		} else {
			chars = append(chars, r)
		}
	}
	for i := 0; i < len(chars); {
		if t.class[chars[i]] == 0 {
			i++
			continue
		}
		first := i
		for i < len(chars) && t.class[chars[i]] != 0 {
			i++
		}
		if i-first > 1 {
			marks := chars[first:i]
			slices.SortStableFunc(marks, func(a, b rune) int { return int(t.class[a]) - int(t.class[b]) })
		}
	}
	out := chars[:0]
	starter, last := -1, uint8(0)
	for _, r := range chars {
		cc := t.class[r]
		if starter >= 0 && (last == 0 || last < cc) {
			if joined := t.join(out[starter], r); joined != 0 {
				out[starter] = joined
				continue
			}
		}
		if cc == 0 {
			starter = len(out)
		}
		out = append(out, r)
		last = cc
	}
	return out
}
func (t *comparisonTables) join(a, b rune) rune {
	if a >= jamoL && a < jamoL+19 && b >= jamoV && b < jamoV+21 {
		return hangulBase + (a-jamoL)*syllablesPerL + (b-jamoV)*28
	}
	if a >= hangulBase && a < hangulBase+hangulCount && (a-hangulBase)%28 == 0 && b > jamoT && b < jamoT+28 {
		return a + b - jamoT
	}
	return t.pairs[uint64(a)<<21|uint64(b)]
}

func (t *comparisonTables) cased(chars []rune, i, step int) bool {
	for ; i >= 0 && i < len(chars); i += step {
		r := chars[i]
		j := sort.Search(len(t.context), func(n int) bool { return t.context[n].hi >= r })
		if j == len(t.context) || t.context[j].lo > r {
			return false
		}
		if t.context[j].kind != 2 {
			return true
		}
	}
	return false
}

// ComparisonText provides only an OCR comparison key. It must never serve
// as a chat identity, an authorization value, a filename or a message body.
func ComparisonText(text string) string {
	t := &comparisonData
	allASCII := true
	for i := 0; i < len(text); i++ {
		if text[i] >= utf8.RuneSelf {
			allASCII = false
			break
		}
	}
	if allASCII {
		return strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' {
				return r + 'a' - 'A'
			}
			if r >= 9 && r <= 13 || r >= 28 && r <= 32 {
				return -1
			}
			return r
		}, text)
	}
	chars := t.nfkc(text)
	words := chars[:0]
	for _, r := range chars {
		// Python \s includes the four ASCII information separators.
		if !unicode.IsSpace(r) && !(r >= 28 && r <= 31) {
			words = append(words, r)
		}
	}
	var out strings.Builder
	out.Grow(len(text))
	for i, r := range words {
		if r == 'Σ' && t.cased(words, i-1, -1) && !t.cased(words, i+1, 1) {
			out.WriteRune('ς')
		} else if lower := t.lower[r]; lower != "" {
			out.WriteString(lower)
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}
