package wxbridge

import (
	"slices"
	"unicode/utf8"
)

// File labels use canonical normalization. OCR's compatibility folding and
// early zero-width removal would change visible names and mark boundaries.
func fileNFC(text string) string {
	t := &comparisonData
	chars := make([]rune, 0, utf8.RuneCountInString(text))
	for _, r := range text {
		if d := r - hangulBase; d >= 0 && d < hangulCount {
			chars = append(chars, jamoL+d/syllablesPerL, jamoV+(d%syllablesPerL)/28)
			if tail := d % 28; tail != 0 {
				chars = append(chars, jamoT+tail)
			}
			continue
		}
		if mapped := t.decomp[r]; mapped != "" {
			i, _ := slices.BinarySearch(fileCanonicalBounds, r+1)
			if i%2 != 0 {
				if nfd := fileCanonicalOverrides[r]; nfd != "" {
					mapped = nfd
				}
				chars = append(chars, []rune(mapped)...)
				continue
			}
		}
		chars = append(chars, r)
	}
	// Canonical ordering remains stable for marks with equal class.
	for i := 0; i < len(chars); {
		if t.class[chars[i]] == 0 {
			i++
			continue
		}
		start := i
		for i < len(chars) && t.class[chars[i]] != 0 {
			i++
		}
		if i-start > 1 {
			slices.SortStableFunc(chars[start:i], func(a, b rune) int { return int(t.class[a]) - int(t.class[b]) })
		}
	}
	joined := chars[:0]
	base, last := -1, uint8(0)
	for _, r := range chars {
		c := t.class[r]
		if base >= 0 && (last == 0 || last < c) {
			if fused := t.join(joined[base], r); fused != 0 {
				joined[base] = fused
				continue
			}
		}
		if c == 0 {
			base = len(joined)
		}
		joined = append(joined, r)
		last = c
	}
	return string(joined)
}
