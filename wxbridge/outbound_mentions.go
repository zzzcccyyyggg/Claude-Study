package wxbridge

import (
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func compactOutput(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// Mentions checks references to out/ files against a supplied inventory.
// No links are followed. Percent escapes and line wrapping are display details.
// The longest matching filename wins. Ambiguous matches never produce bytes.
func (o *Outbound) Mentions(now time.Time, peer, text string, files []Attachment) []FileDecision {
	if !validLabel(peer) {
		return []FileDecision{{Status: "drop", Reason: "invalid-peer"}}
	}
	if decoded, err := url.PathUnescape(text); err == nil && utf8.ValidString(decoded) {
		text = decoded
	}
	var found, missing []string
	known := map[string]bool{}
	for pos := 0; pos < len(text); {
		i := strings.Index(text[pos:], "out/")
		if i < 0 {
			break
		}
		i += pos
		pos = i + 4
		if i > 0 {
			prev := text[i-1]
			if prev >= '0' && prev <= '9' || prev >= 'a' && prev <= 'z' || prev >= 'A' && prev <= 'Z' || strings.ContainsRune("-_.", rune(prev)) {
				continue
			}
		}
		tail := text[pos:min(len(text), pos+1024)]
		rest := compactOutput(tail)
		name := ""
		longest := 0
		for _, f := range files {
			if !safeOutputName(f.Name) {
				continue
			}
			key := compactOutput(f.Name)
			if len(key) > 0 && strings.HasPrefix(rest, key) {
				if len(key) > longest {
					name, longest = f.Name, len(key)
				} else if len(key) == longest {
					name = ""
				}
			}
		}
		if longest > 0 {
			if name != "" && !known[name] {
				found = append(found, name)
				known[name] = true
			}
			continue
		}
		if !strings.HasSuffix(text[:i], "transfer/") || len(missing) >= 3 {
			continue
		}
		if n := strings.IndexFunc(tail, func(r rune) bool {
			return unicode.IsSpace(r) || strings.ContainsRune("()[]<>\"'，。、；：！？（）「」『』《》\x60", r)
		}); n >= 0 {
			tail = tail[:n]
		}
		tail = strings.TrimRight(tail, ".,;")
		if strings.LastIndexByte(tail, '.') > 0 && safeOutputName(tail) && !heldName(tail) && !known[tail] {
			missing = append(missing, tail)
			known[tail] = true
		}
	}
	var results []FileDecision
	if len(found) > 3 {
		d := FileDecision{Status: "drop", Reason: "many", Peer: peer}
		for _, name := range found {
			if !heldName(name) && len(d.Choices) < 10 {
				d.Choices = append(d.Choices, name)
			}
		}
		results = append(results, d)
	} else {
		for _, name := range found {
			for _, f := range files {
				if f.Name == name {
					results = append(results, o.Check(now, peer, "mention", f))
					break
				}
			}
		}
	}
	for _, name := range missing {
		results = append(results, FileDecision{Status: "drop", Reason: "not-found", Peer: peer, Name: name})
	}
	return results
}
