package wxbridge

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"
)

const seenKeep = 50

// DecodeSeen reads one offline bubbles.json value. A nil result means no
// usable baseline. An empty but non-nil slice means an observed empty chat.
// Old exports are filtered on load, but only truncated on the next commit.
func DecodeSeen(raw []byte) []ChatRow {
	var entries []json.RawMessage
	if !utf8.Valid(raw) || json.Unmarshal(raw, &entries) != nil || entries == nil {
		return nil
	}
	rows := make([]ChatRow, 0, min(seenKeep, len(entries)))
	for _, entry := range entries {
		// Match literal field names, not encoding/json's case-insensitive
		// struct matching. Null text and an empty string are different.
		var fields map[string]json.RawMessage
		var side string
		var text *string
		if json.Unmarshal(entry, &fields) != nil ||
			json.Unmarshal(fields["side"], &side) != nil || (side != "L" && side != "R") ||
			json.Unmarshal(fields["text"], &text) != nil || text == nil {
			continue
		}
		rows = append(rows, ChatRow{side, *text})
	}
	return rows
}

// EncodeSeen stores only side and text. null represents the absence of a
// prior screen. It is deliberately distinct from the JSON array [].
func EncodeSeen(rows []ChatRow) []byte {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	_ = enc.Encode(rows)
	return bytes.TrimSuffix(out.Bytes(), []byte{'\n'})
}

// SeenPlan describes a screen without changing state. New includes outgoing
// bubbles too, so its indexes are independent of the number of requests sent.
type SeenPlan struct {
	How  string    `json:"how"`
	Base []ChatRow `json:"base"`
	New  []ChatRow `json:"new"`
}

func PlanSeen(previous, current []ChatRow) SeenPlan {
	var before []bubble
	if previous != nil {
		before = chatHistory(previous)
	}
	how, cut := align(before, chatHistory(current), currentComparison.historyMatch())
	base := previous
	if how == "first" || how == "lost" {
		base = current
	}
	return SeenPlan{How: how, Base: append([]ChatRow{}, base...), New: append([]ChatRow{}, current[cut:]...)}
}

// Commit returns an independent baseline. Omitting n selects all new rows.
// An explicit n follows Python's [:n], including negative slice endpoints.
func (p SeenPlan) Commit(n ...int) []ChatRow {
	count := len(p.New)
	if len(n) > 0 {
		count = n[0]
	}
	return seenPrefix(p.Base, p.New, count)
}

func seenPrefix[T any](base, fresh []T, count int) []T {
	if count < 0 {
		count = max(0, len(fresh)+count)
	}
	count = min(count, len(fresh))
	tail := fresh[max(0, count-seenKeep):count]
	base = base[max(0, len(base)+len(tail)-seenKeep):]
	rows := make([]T, 0, len(base)+len(tail))
	rows = append(rows, base...)
	return append(rows, tail...)
}

// LoadSeen sets only the selected chat's screen baseline. It does not
// modify message IDs, routing, pending batches, or dispatch state. The
// caller owns access checks and must supply a trusted offline snapshot.
func (b *Bridge) LoadSeen(title string, group bool, raw []byte) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.selected(title)
	if p == nil || p.group() != group {
		return false
	}
	rows := DecodeSeen(raw)
	p.screen = nil
	if rows != nil {
		p.screen = chatHistory(rows)
	}
	return true
}

// ExportSeen returns a detached snapshot for one exact chat only. It can
// contain message text and must not be added to public status or audit logs.
func (b *Bridge) ExportSeen(title string, group bool) ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.selected(title)
	if p == nil || p.group() != group {
		return nil, false
	}
	var rows []ChatRow
	if p.screen != nil {
		rows = make([]ChatRow, len(p.screen))
		for i, row := range p.screen {
			rows[i] = ChatRow{row.side, row.text}
		}
	}
	return EncodeSeen(rows), true
}
