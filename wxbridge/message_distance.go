package wxbridge

import "math/bits"

// Only incoming message evidence uses the longer comparison. Event replay,
// screen alignment and checking whether a reply was sent keep their own limits.
func sourceMatches(value, ocr string) bool {
	a, b := ComparisonText(StripEmoji(value)), ComparisonText(ocr)
	if a == b {
		return true
	}
	// The source applies squash once more inside similarity. A combining
	// mark and its base may have become adjacent during the first pass.
	left, right := ComparisonText(a), ComparisonText(b)
	if len(left) <= 4096 && len(right) <= 4096 {
		if closeEnough(left, right, 85, false) {
			return true
		}
	} else if longSourceMatch([]rune(left), []rune(right)) {
		return true
	}
	// The one-edit exception uses the original, single-pass keys.
	return len(a) <= 8*4 && len(b) <= 8*4 && len([]rune(a)) <= 8 && len([]rune(b)) <= 8 &&
		closeEnough(a, b, 85, true)
}

func longSourceMatch(a, b []rune) bool {
	if len(a) < len(b) {
		a, b = b, a
	}
	// Compute the threshold before removing common parts.
	limit := len(a) * 15 / 100
	if len(a)-len(b) > limit {
		return false
	}
	for len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	if len(a) <= limit {
		return true
	}
	// Substitutions and a final insertion/deletion give an upper bound.
	if alignedCostWithin(a, b, limit) {
		return true
	}
	// Both strings together fit in one 128 KiB event. Compatibility
	// expansions can make the comparison larger than the original input.
	// Bound the worst-case work for those non-identical expanded strings.
	if int64(len(a))*int64((len(b)+63)/64) > 1<<27 {
		// A single insertion can shift nearly identical expanded text.
		// Prove a match with a short edit script before declining the
		// much larger distance matrix. This never lowers the threshold.
		for shift := 1; shift <= 8 && shift <= len(b); shift++ {
			if alignedCostWithin(a[shift:], b, limit-shift) || alignedCostWithin(a, b[shift:], limit-shift) {
				return true
			}
		}
		return false
	}
	return withinMessageDistance(a, b, limit)
}

func alignedCostWithin(a, b []rune, limit int) bool {
	if len(a) < len(b) {
		a, b = b, a
	}
	limit -= len(a) - len(b)
	if limit < 0 {
		return false
	}
	for i, c := range b {
		if c != a[i] {
			limit--
			if limit < 0 {
				return false
			}
		}
	}
	return true
}

type matchWord struct {
	index int
	mask  uint64
}

// A bit-vector Levenshtein row holds adjacent distance differences in
// two bitsets. Each word processes 64 code points. Store only non-empty
// character masks so a long message of distinct CJK runes uses linear space.
func withinMessageDistance(text, pattern []rune, limit int) bool {
	return boundedEditDistance(text, pattern, limit) <= limit
}

// boundedEditDistance returns the exact distance up to limit. Scores
// above that threshold may stop early once no suffix could rescue them.
func boundedEditDistance(text, pattern []rune, limit int) int {
	if len(pattern) == 0 {
		return len(text)
	}
	positions := make(map[rune][]matchWord)
	for i, c := range pattern {
		words := positions[c]
		if len(words) == 0 || words[len(words)-1].index != i/64 {
			words = append(words, matchWord{index: i / 64})
		}
		words[len(words)-1].mask |= uint64(1) << uint(i%64)
		positions[c] = words
	}
	blocks := (len(pattern) + 63) / 64
	positive, negative := make([]uint64, blocks), make([]uint64, blocks)
	for i := range positive {
		positive[i] = ^uint64(0)
	}
	endBit := uint64(1) << uint((len(pattern)-1)%64)
	score := len(pattern)
	for i, c := range text {
		matches := positions[c]
		var carry, shiftMinus uint64
		shiftPlus := uint64(1)
		for j, p := range positive {
			var equal uint64
			if len(matches) > 0 && matches[0].index == j {
				equal = matches[0].mask
				matches = matches[1:]
			}
			vertical := equal | negative[j]
			sum, next := bits.Add64(equal&p, p, carry)
			carry = next
			horizontal := (sum ^ p) | equal
			plus := negative[j] | ^(horizontal | p)
			minus := p & horizontal
			if j == blocks-1 {
				if plus&endBit != 0 {
					score++
				}
				if minus&endBit != 0 {
					score--
				}
			}
			plus, shiftPlus = plus<<1|shiftPlus, plus>>63
			minus, shiftMinus = minus<<1|shiftMinus, minus>>63
			positive[j] = minus | ^(vertical | plus)
			negative[j] = plus & vertical
		}
		if score-(len(text)-1-i) > limit {
			return limit + 1
		}
	}
	return score
}
