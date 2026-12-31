package workspace

import (
	"bytes"
	"encoding/json"
	"strconv"
	"unicode/utf8"
)

// The bridge compares file bytes. Keep the original field order, separators,
// UTF-8 strings and final LF even when only the feature profile changes.
type nativeRoster struct {
	Contacts []Contact `json:"contacts"`
	Groups   []Group   `json:"groups,omitempty"`
	Private  *bool     `json:"private,omitempty"`
	Group    *bool     `json:"group,omitempty"`
}

func nativeRosterText(r Record, features Features) ([]byte, error) {
	people := r.Contacts
	if len(people) == 0 && r.Contact != "" {
		people = []Contact{{Name: r.Contact, Agent: "claude"}}
	}
	if len(people) == 0 {
		return nil, ErrInvalid
	}
	data := nativeRoster{Contacts: people, Groups: r.Groups}
	off := false
	if !features.Comm || !features.Private {
		data.Contacts = []Contact{}
		data.Private = &off
	}
	if !features.Comm || !features.Group {
		data.Groups = nil
		data.Group = &off
	}
	var compact bytes.Buffer
	enc := json.NewEncoder(&compact)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(data); e != nil {
		return nil, ErrInvalid
	}
	// Go also escapes the two JavaScript line separators. Preserve them
	// literally in this file, without touching escaped quotes or backslashes.
	raw := compact.Bytes()
	out := make([]byte, 0, len(raw)+64)
	quoted := false
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if quoted && ch == '\\' {
			if bytes.HasPrefix(raw[i:], []byte(`\u2028`)) || bytes.HasPrefix(raw[i:], []byte(`\u2029`)) {
				out = utf8.AppendRune(out, '\u2028'+rune(raw[i+5]-'8'))
				i += 5
				continue
			}
			out = append(out, ch, raw[i+1])
			i++
			continue
		}
		if ch == '"' {
			quoted = !quoted
		}
		out = append(out, ch)
		if !quoted && (ch == ':' || ch == ',') {
			out = append(out, ' ')
		}
	}
	return out, nil
}

// PendingControlRoster renders the last successfully installed selection
// for a history-backed backup. The selection's contents must still match
// the saved administrator record for that allocation.
func PendingControlRoster(c Record, previous []byte) ([]byte, error) {
	var old nativeRoster
	if json.Unmarshal(previous, &old) != nil || c.Role != Comm {
		return nil, ErrInvalid
	}
	f := Features{Private: old.Private == nil, Group: old.Group == nil}
	f.Comm = f.Private || f.Group
	raw, err := nativeRosterText(c, f)
	if err != nil || !nativeRosterMatches(previous, raw) {
		return nil, ErrInvalid
	}
	return raw, nil
}

// NativeControl renders one communication zone's control files into owned
// byte slices. This works while stopped and grants no access to either zone.
// The independently issued mode.json request must be added by its owner.
func (m *Manager) NativeControl(commID string) (map[string][]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c := m.records[commID]
	if c == nil {
		return nil, ErrNotFound
	}
	if c.Role != Comm || c.retired() {
		return nil, ErrDenied
	}
	w := m.records[c.Target]
	if w == nil || w.Role != Work || w.retired() || w.generation != c.targetGeneration || w.User != w.ID && !validUser(w.User) {
		return nil, ErrDenied
	}
	roster, e := nativeRosterText(c.Record, m.features)
	if e != nil {
		return nil, e
	}
	files := map[string][]byte{"contacts.json": roster, "target-home": []byte("/home/" + w.User + "\n")}
	if enabled, exists := c.Components["wxbridge"]; exists && !enabled {
		files["off"] = []byte{}
	}
	return files, nil
}

// NativeMode encodes a requested mode and its millisecond sequence.
// It does not update a bridge's live mode or its last processed sequence.
func NativeMode(mode string, seq int64) ([]byte, error) {
	if (mode != "manual" && mode != "auto") || seq < 0 {
		return nil, ErrInvalid
	}
	return []byte(`{"mode": "` + mode + `", "seq": ` + strconv.FormatInt(seq, 10) + "}\n"), nil
}

// Follow the expected shape. An object member is consumed exactly once,
// so escaped duplicate names and case aliases cannot replace a recipient.
// Array order matters, in particular for the first private contact.
func matchRosterValue(d *json.Decoder, want any) bool {
	tok, err := d.Token()
	if err != nil {
		return false
	}
	switch v := want.(type) {
	case map[string]any:
		if tok != json.Delim('{') {
			return false
		}
		for d.More() {
			t, err := d.Token()
			k, ok := t.(string)
			expected, found := v[k]
			if err != nil || !ok || !found || !matchRosterValue(d, expected) {
				return false
			}
			delete(v, k)
		}
		end, err := d.Token()
		return err == nil && end == json.Delim('}') && len(v) == 0
	case []any:
		if tok != json.Delim('[') {
			return false
		}
		for _, item := range v {
			if !d.More() || !matchRosterValue(d, item) {
				return false
			}
		}
		end, err := d.Token()
		return err == nil && end == json.Delim(']')
	default:
		return tok == want
	}
}

// encoding/json converts an unpaired surrogate to U+FFFD. Do not let
// malformed source text match a literal replacement character in a name.
// Called only after json.Valid has checked all escape lengths and digits.
func pairedRosterEscapes(raw []byte) bool {
	high := false
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' || raw[i+1] != 'u' {
			if high {
				return false
			}
			if raw[i] == '\\' {
				i++
			}
			continue
		}
		n, _ := strconv.ParseUint(string(raw[i+2:i+6]), 16, 16)
		if high != (n >= 0xdc00 && n <= 0xdfff) {
			return false
		}
		high = n >= 0xd800 && n <= 0xdbff
		i += 5
	}
	return !high
}

func nativeRosterMatches(raw, expected []byte) bool {
	if len(raw) > 16384 || !utf8.Valid(raw) || !json.Valid(raw) {
		return false
	}
	if bytes.Equal(raw, expected) {
		return true
	}
	var want any
	return pairedRosterEscapes(raw) && json.Unmarshal(expected, &want) == nil && matchRosterValue(json.NewDecoder(bytes.NewReader(raw)), want)
}

// CheckNativeControl checks an already collected, unprefixed set of files.
// Legacy snapshots may omit target-home. An absent mode request is ("",0);
// a real request with sequence zero retains its mode. No state is changed.
func (m *Manager) CheckNativeControl(commID string, files map[string][]byte) (mode string, seq int64, err error) {
	expected, e := m.NativeControl(commID)
	if e != nil {
		return "", 0, e
	}
	if len(files) > 4 || !nativeRosterMatches(files["contacts.json"], expected["contacts.json"]) {
		return "", 0, ErrInvalid
	}
	_, off := files["off"]
	_, wantOff := expected["off"]
	if off != wantOff {
		return "", 0, ErrInvalid
	}
	for key, data := range files {
		switch key {
		case "contacts.json":
		case "off", "target-home":
			if !bytes.Equal(data, expected[key]) {
				return "", 0, ErrInvalid
			}
		case "mode.json":
			if len(data) > 16<<10 {
				return "", 0, ErrInvalid
			}
			keys, e := requestFields(data, map[string]any{"mode": &mode, "seq": &seq})
			if e != nil || len(keys) != 2 || seq < 0 || mode != "manual" && mode != "auto" {
				return "", 0, ErrInvalid
			}
		default:
			return "", 0, ErrInvalid
		}
	}
	return mode, seq, nil
}
