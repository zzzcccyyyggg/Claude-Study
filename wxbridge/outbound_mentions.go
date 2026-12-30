package wxbridge

import (
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const MentionLimit = 3

func outputSpace(r rune) bool { return unicode.IsSpace(r) || r >= 28 && r <= 31 }

func compactOutput(s string) string {
	return strings.Map(func(r rune) rune {
		if outputSpace(r) {
			return -1
		}
		return r
	}, s)
}

func hexDigit(b byte) int {
	switch {
	case b >= '0' && b <= '9':
		return int(b - '0')
	case b >= 'a' && b <= 'f':
		return int(b-'a') + 10
	case b >= 'A' && b <= 'F':
		return int(b-'A') + 10
	}
	return -1
}

// Decode individual percent escapes even if another one is malformed. A
// plus is literal in a path. Map decoded offsets to the same source mention
// so competing literal/escaped filenames cannot select two different files.
func unquoteOutput(text string, positions bool) (string, []int) {
	if !strings.Contains(text, "%") {
		return text, nil
	}
	buf := make([]byte, 0, len(text))
	var offsets []int
	for i := 0; i < len(text); i++ {
		if positions {
			offsets = append(offsets, i)
		}
		b := text[i]
		if b == '%' && i+2 < len(text) {
			a, c := hexDigit(text[i+1]), hexDigit(text[i+2])
			if a >= 0 && c >= 0 {
				b = byte(a*16 + c)
				i += 2
			}
		}
		buf = append(buf, b)
	}
	if utf8.Valid(buf) {
		return string(buf), offsets
	}
	// Invalid escaped bytes become replacement characters. They do not
	// discard independent, correctly encoded references later in the reply.
	var out strings.Builder
	var mapped []int
	for i := 0; i < len(buf); {
		r, n := utf8.DecodeRune(buf[i:])
		start := out.Len()
		out.WriteRune(r)
		if positions {
			for k := start; k < out.Len(); k++ {
				mapped = append(mapped, offsets[i])
			}
		}
		i += n
	}
	return out.String(), mapped
}

func outBoundary(b byte) bool {
	return !(asciiOutputAlnum(b) || b == '.' || b == '_' || b == '-')
}
func asciiOutputAlnum(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z'
}
func outMarkers(text string, visit func(pos int) bool) {
	for start := 0; ; {
		n := strings.Index(text[start:], "out/")
		if n < 0 {
			return
		}
		n += start
		if (n == 0 || outBoundary(text[n-1])) && !visit(n) {
			return
		}
		start = n + 4
	}
}

// WantsFiles is only a quick prefilter. It does not examine any inventory.
func WantsFiles(text string) bool {
	if !strings.Contains(text, "out/") && !strings.Contains(strings.ToLower(text), "out%2f") {
		return false
	}
	hit := false
	stop := func(int) bool { hit = true; return false }
	outMarkers(text, stop)
	if !hit {
		decoded, _ := unquoteOutput(text, false)
		if decoded != text {
			outMarkers(decoded, stop)
		}
	}
	return hit
}

// A missing notification requires transfer/out/ and a 1-8 character
// ASCII alphanumeric extension. Match the last suitable dot in a token.
func namedOutputs(text string, visit func(string) bool) {
	const marker = "transfer/out/"
	for {
		n := strings.Index(text, marker)
		if n < 0 {
			return
		}
		text = text[n+len(marker):]
		end := strings.IndexFunc(text, func(r rune) bool {
			return outputSpace(r) || strings.ContainsRune("()[]<>\"'\x60，。、；：！？（）「」『』《》", r)
		})
		if end < 0 {
			end = len(text)
		}
		matched := 0
		for i := end - 2; i > 0; i-- {
			if text[i] != '.' {
				continue
			}
			j := i + 1
			for j < end && asciiOutputAlnum(text[j]) {
				j++
			}
			if size := j - i - 1; size > 0 && size <= 8 {
				matched = j
				break
			}
		}
		if matched == 0 {
			text = text[end:]
			continue
		}
		if !visit(text[:matched]) {
			return
		}
		text = text[matched:]
	}
}

// HasNamedOutput selects replies which need feedback if listing fails.
func HasNamedOutput(text string) bool {
	hit := false
	stop := func(string) bool { hit = true; return false }
	namedOutputs(text, stop)
	if !hit {
		decoded, _ := unquoteOutput(text, false)
		if decoded != text {
			namedOutputs(decoded, stop)
		}
	}
	return hit
}

func outputPrefix(s string, limit int) string {
	for i := range s {
		if limit == 0 {
			return s[:i]
		}
		limit--
	}
	return s
}

// FindMentions considers only names supplied by an authorized caller.
// The first result is ordered by literal references, then decoded ones.
// The second is all reportable missing names. Use PlanMentions before
// fetching bytes, to enforce the per-reply cap and filter protected names.
func FindMentions(text string, names []string) (found, missing []string) {
	return findMentions(text, names, false)
}

func findMentions(text string, names []string, reportNested bool) (found, missing []string) {
	keys := map[string]string{}
	longest := 0
	for _, name := range names {
		if !safeOutputName(name) {
			continue
		}
		key := compactOutput(name)
		if key == "" {
			continue
		}
		if _, ok := keys[key]; ok {
			keys[key] = ""
		} else {
			keys[key] = name
		}
		longest = max(longest, utf8.RuneCountInString(name))
	}
	byPos := map[int]string{}
	var order []int
	absent := map[string]bool{}
	blocked := map[int]bool{}
	scan := func(s string, offsets []int) {
		if longest > 0 {
			// A nested reference must not select a top-level prefix or
			// another "out/" marker inside the same reference. Suppress both
			// its raw and percent-decoded interpretations at the same offset.
			end := 0
			outMarkers(s, func(pos int) bool {
				if reportNested {
					if pos >= end {
						end = nestedOutputEnd(s, pos)
					}
					if pos < end {
						if offsets != nil {
							pos = offsets[pos]
						}
						blocked[pos] = true
						return true
					}
				}
				tail := compactOutput(outputPrefix(s[pos+4:], 4*longest+200))
				// All hits are prefixes. Walking UTF-8 byte boundaries
				// gives the longest hit without tie-breaking by map order.
				for n := min(200, len(tail)); n > 0; n-- {
					name, ok := keys[tail[:n]]
					if !ok {
						continue
					}
					if offsets != nil {
						pos = offsets[pos]
					}
					prev, exists := byPos[pos]
					if !exists {
						order = append(order, pos)
						byPos[pos] = name
					} else if prev != name {
						byPos[pos] = ""
					}
					break
				}
				return true
			})
		}
		namedOutputs(s, func(raw string) bool {
			want, _ := unquoteOutput(raw, false)
			if absent[want] {
				return true
			}
			if reportNested {
				if !(nativeSafeName(want) && !RedactSensitive(want)) && !NestedMissingLabel(want) {
					return true
				}
			} else if !VisibleOutputName(want) {
				return true
			}
			needle := compactOutput(want)
			for key := range keys {
				if strings.HasPrefix(key, needle) {
					return true
				}
			}
			absent[want] = true
			missing = append(missing, want)
			return true
		})
	}
	scan(text, nil)
	if plain, offsets := unquoteOutput(text, true); plain != text {
		scan(plain, offsets)
	}
	seen := map[string]bool{}
	for _, pos := range order {
		name := byPos[pos]
		if name != "" && !blocked[pos] && !seen[name] {
			seen[name] = true
			found = append(found, name)
		}
	}
	return
}

// Filename matching uses lower() alone. OCR normalization, case folding
// and stripping internal spaces would each broaden this comparison.
func outputLower(s string) string {
	var b strings.Builder
	chars := []rune(s)
	for i, r := range chars {
		if r == 'Σ' && comparisonData.cased(chars, i-1, -1) && !comparisonData.cased(chars, i+1, 1) {
			b.WriteRune('ς')
		} else if lower := comparisonData.lower[r]; lower != "" {
			b.WriteString(lower)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// MatchOutput resolves a nonempty explicit selector within a preauthorized
// inventory. Unique hits and ties are mutually exclusive. A raw hit is
// metadata only and must never bypass PlanGet or Outbound.Check.
func MatchOutput(want string, names []string) (match string, many []string) {
	want = strings.TrimSpace(want)
	if want == "" || !outputSelector(want) {
		return "", nil
	}
	needle := outputLower(want)
	best := 4
	for _, name := range names {
		if !safeOutputName(name) {
			continue
		}
		rank := 1
		if name != want {
			low := outputLower(name)
			if low == needle {
				rank = 2
			} else if strings.Contains(low, needle) {
				rank = 3
			} else {
				continue
			}
		}
		if rank < best {
			many = nil
			best = rank
		}
		if rank == best {
			many = append(many, name)
		}
	}
	if len(many) == 1 {
		return many[0], nil
	}
	return "", many
}

func outputChoices(names []string) []string {
	var choices []string
	for _, name := range names {
		if safeOutputName(name) && !heldName(name) {
			choices = append(choices, name)
			if len(choices) == 10 {
				break
			}
		}
	}
	return choices
}

func outputCandidate(peer, name string) FileDecision {
	if heldName(name) || !safeOutputName(name) {
		return FileDecision{Status: "held", Reason: "name", Peer: peer}
	}
	return FileDecision{Status: "candidate", Peer: peer, Name: name}
}

// A selector may be a supported extension. It is never a path and is
// never used for download. Every matching entry must still pass the
// complete name and content checks independently.
func outputSelector(s string) bool {
	switch strings.ToLower(s) {
	case ".txt", ".md", ".json", ".csv", ".log", ".pdf", ".png", ".jpg", ".jpeg", ".jpe", ".gif", ".webp", ".docx", ".xlsx", ".pptx", ".zip":
		return true
	}
	return safeOutputName(s)
}

// PlanGet never stages bytes. Only "candidate" identifies an item to fetch.
func PlanGet(peer, want string, names []string) FileDecision {
	return planGet(peer, want, names, false)
}

// PlanGetBeforeExtensions reproduces the old selector check during replay.
func PlanGetBeforeExtensions(peer, want string, names []string) FileDecision {
	return planGet(peer, want, names, true)
}

func planGet(peer, want string, names []string, legacy bool) FileDecision {
	if !validLabel(peer) {
		return FileDecision{Status: "drop", Reason: "invalid-peer"}
	}
	want = strings.TrimSpace(want)
	d := FileDecision{Peer: peer, Status: "drop", Reason: "not-found"}
	if want == "" {
		d.Reason, d.Choices = "list", outputChoices(names)
		return d
	}
	if !outputSelector(want) || (legacy && !safeOutputName(want)) {
		d.Status, d.Reason = "held", "name"
		return d
	}
	name, many := MatchOutput(want, names)
	if name != "" {
		return outputCandidate(peer, name)
	}
	if len(many) > 0 {
		d.Reason, d.Choices = "ambiguous", outputChoices(many)
	}
	return d
}

// PlanMentions is the metadata-only counterpart to Mentions.
func PlanMentions(peer, text string, names []string) []FileDecision {
	plan, _ := PlanDirectoryMentions(peer, text, names, nil)
	return plan
}

// PlanDirectoryMentions matches against the complete private inventory,
// then omits files already handled by the reply or a live offer. Remove
// them before applying the limits so they cannot hide a real missing file.
// The second result names only ordinary directory hits for a long listing.
func PlanDirectoryMentions(peer, text string, names, handled []string) ([]FileDecision, []string) {
	return planDirectoryMentions(peer, text, names, handled, false)
}

// PlanReplyMentions also reports safe subdirectory references as missing.
// Only the supplied, flat inventory can produce a download candidate.
func PlanReplyMentions(peer, text string, names, handled []string) ([]FileDecision, []string) {
	return planDirectoryMentions(peer, text, names, handled, true)
}

func planDirectoryMentions(peer, text string, names, handled []string, reportNested bool) ([]FileDecision, []string) {
	if !validLabel(peer) {
		return []FileDecision{{Status: "drop", Reason: "invalid-peer"}}, nil
	}
	if len(handled) != 0 {
		// Do not collapse distinct names that become ambiguous after
		// whitespace removal. FindMentions must still see both spellings.
		names = slices.Clone(names)
		for _, name := range handled {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	found, missing := findMentions(text, names, reportNested)
	found = slices.DeleteFunc(found, func(name string) bool { return slices.Contains(handled, name) })
	var results []FileDecision
	if len(found) > MentionLimit {
		results = append(results, FileDecision{Status: "drop", Reason: "many", Peer: peer, Choices: outputChoices(found)})
	} else {
		for _, name := range found {
			results = append(results, outputCandidate(peer, name))
		}
	}
	for _, name := range missing[:min(MentionLimit, len(missing))] {
		results = append(results, FileDecision{Status: "drop", Reason: "not-found", Peer: peer, Name: name})
	}
	if len(found) > MentionLimit {
		return results, found
	}
	return results, nil
}

func outputNames(files []Attachment) []string {
	names := make([]string, len(files))
	for i := range files {
		names[i] = files[i].Name
	}
	return names
}

func (o *Outbound) resolveOutput(now time.Time, d FileDecision, how string, files []Attachment) FileDecision {
	if d.Status != "candidate" {
		return d
	}
	for _, file := range files {
		if file.Name == d.Name {
			return o.Check(now, d.Peer, how, file)
		}
	}
	return FileDecision{Status: "drop", Reason: "not-found", Peer: d.Peer}
}

// Get rechecks all bytes on explicit retrieval, including manual offers.
func (o *Outbound) Get(now time.Time, peer, want string, files []Attachment) FileDecision {
	return o.resolveOutput(now, PlanGet(peer, want, outputNames(files)), "get", files)
}

// Mentions never follows a path or URI supplied in a reply.
func (o *Outbound) Mentions(now time.Time, peer, text string, files []Attachment) []FileDecision {
	results := PlanMentions(peer, text, outputNames(files))
	for i, d := range results {
		results[i] = o.resolveOutput(now, d, "mention", files)
	}
	return results
}
