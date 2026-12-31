package workspace

import (
	"bytes"
	"encoding/json"
)

// The control command preserves a nonnegative, arbitrary precision age.
// Keep the ordinary struct shape and order used by prior event hashes.
func (v BridgeStatus) MarshalJSON() ([]byte, error) {
	type plain BridgeStatus
	if v.wideAge == "" {
		return json.Marshal(plain(v))
	}
	return json.Marshal(struct {
		plain
		Age json.Number `json:"age"`
	}{plain(v), json.Number(v.wideAge)})
}

// The native status reader uses Python's json.loads, which also accepts
// these three bare constants. None qualifies as a typed field. Replace
// only unquoted literals, then run the normal JSON decoder again. This
// does not change the parser used for commands, imports or history.
func statusNumbers(raw []byte) []byte {
	b := bytes.Clone(raw)
	inString := false
	for i := 0; i < len(b); i++ {
		if inString {
			if b[i] == '\\' {
				i++
			} else if b[i] == '"' {
				inString = false
			}
			continue
		}
		if b[i] == '"' {
			inString = true
			continue
		}
		if i > 0 && !bytes.ContainsRune([]byte(" \t\n\r[:,"), rune(b[i-1])) {
			continue
		}
		for _, token := range []string{"NaN", "Infinity", "-Infinity"} {
			if !bytes.HasPrefix(b[i:], []byte(token)) {
				continue
			}
			end := i + len(token)
			if end < len(b) && !bytes.ContainsRune([]byte(" \t\n\r,]}"), rune(b[end])) {
				continue
			}
			// 0.0, like a nonfinite float, fails all selected integer,
			// string and boolean field checks and fits even a 3-byte NaN.
			copy(b[i:], "0.0")
			for j := i + 3; j < end; j++ {
				b[j] = ' '
			}
			i = end - 1
			break
		}
	}
	return b
}
