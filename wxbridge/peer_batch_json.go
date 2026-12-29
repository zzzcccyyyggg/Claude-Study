package wxbridge

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	peerJSONLimit = 4 << 20
	peerItemLimit = 256
	pendingTTL    = 10 * time.Minute
)

type peerBatchItem struct {
	Kind   string `json:"kind"`
	Name   string `json:"name,omitempty"`
	Target string `json:"target,omitempty"`
	Text   string `json:"text,omitempty"`
}

type peerBatchRecord struct {
	Items   []peerBatchItem `json:"items"`
	Started json.Number     `json:"started"`
	Last    json.Number     `json:"last"`
	Until   json.Number     `json:"until"`
}

type peerPendingRecord struct {
	Text   string      `json:"text"`
	Target *string     `json:"target"`
	At     json.Number `json:"at"`
	Group  string      `json:"group,omitempty"`
	Sender string      `json:"sender,omitempty"`
}

// Require exact field names, including on each item. Unmarshal into a
// struct alone would silently accept case variants and repeated keys.
func peerObject(raw []byte) (map[string]json.RawMessage, bool) {
	if len(raw) > peerJSONLimit || !utf8.Valid(raw) {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, e := d.Token(); e != nil || tok != json.Delim('{') {
		return nil, false
	}
	fields := map[string]json.RawMessage{}
	for d.More() {
		tok, e := d.Token()
		name, ok := tok.(string)
		if e != nil || !ok || fields[name] != nil || len(fields) >= 5 {
			return nil, false
		}
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return nil, false
		}
		fields[name] = v
	}
	if tok, e := d.Token(); e != nil || tok != json.Delim('}') {
		return nil, false
	}
	if _, e := d.Token(); e != io.EOF {
		return nil, false
	}
	return fields, true
}

func peerString(raw []byte) string {
	var s string
	if json.Unmarshal(raw, &s) != nil || strings.ContainsRune(s, utf8.RuneError) {
		return ""
	}
	return s
}

func peerMessage(text string) bool {
	return len(text) <= 128<<10 && strings.TrimSpace(text) != "" && utf8.ValidString(text) &&
		!strings.ContainsRune(text, utf8.RuneError) && strings.IndexFunc(text, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	}) < 0
}

// Wall-clock seconds are JSON numbers. Keep the fractional part when
// restoring a deadline even at epochs where a float loses nanoseconds.
func peerStamp(t time.Time) json.Number {
	s := strconv.FormatInt(t.Unix(), 10)
	if ns := t.Nanosecond(); ns > 0 {
		s += "." + strings.TrimRight(strconv.Itoa(1_000_000_000 + ns)[1:], "0")
	}
	return json.Number(s)
}

func peerTime(raw []byte) (time.Time, bool) {
	if len(raw) == 0 || len(raw) > 48 || raw[0] < '0' || raw[0] > '9' {
		return time.Time{}, false
	}
	s := string(raw)
	if strings.ContainsAny(s, "eE") {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsInf(v, 0) || v < 0 || v >= 253402300800 {
			return time.Time{}, false
		}
		s = strconv.FormatFloat(v, 'f', -1, 64)
	}
	whole, frac, _ := strings.Cut(s, ".")
	sec, e := strconv.ParseInt(whole, 10, 64)
	if e != nil || sec < 0 || sec >= 253402300800 {
		return time.Time{}, false
	}
	ns, e := strconv.ParseInt((frac + "000000000")[:9], 10, 64)
	if e != nil {
		return time.Time{}, false
	}
	if len(frac) > 9 && frac[9] >= '5' {
		ns++
	}
	return time.Unix(sec, ns).UTC(), true
}

func peerFileLabel(name string) bool {
	if !inboundLabel(name) || len(name) > 122 {
		return false
	}
	dot := strings.LastIndexByte(name, '.')
	if dot < 1 || strings.ContainsAny(name[:1], "._-") {
		return false
	}
	for _, r := range name[:dot] {
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune("().-_", r) {
			return false
		}
	}
	switch name[dot+1:] {
	case "txt", "md", "json", "csv", "log", "jpg", "png", "gif", "webp", "pdf", "zip", "docx", "xlsx", "pptx":
		return true
	}
	return false
}

func decodePeerBatch(raw []byte) (*batch, []string, bool) {
	fields, ok := peerObject(raw)
	if !ok {
		return nil, nil, false
	}
	if len(fields) == 0 {
		return nil, []string{}, true
	}
	if len(fields) != 3 && len(fields) != 4 || len(fields) == 4 && fields["until"] == nil {
		return nil, nil, false
	}
	start, validStart := peerTime(fields["started"])
	last, validLast := peerTime(fields["last"])
	if !validStart || !validLast || last.Before(start) || last.Sub(start) >= time.Minute {
		return nil, nil, false
	}
	until := last.Add(10 * time.Second)
	if v := fields["until"]; v != nil && string(v) != "null" {
		deadline, ok := peerTime(v)
		if !ok || deadline.After(until) {
			return nil, nil, false
		}
		if !deadline.Equal(time.Unix(0, 0)) {
			until = deadline
		}
	}
	q := &batch{start: start, last: last, until: until}
	var names []string
	d := json.NewDecoder(bytes.NewReader(fields["items"]))
	if tok, e := d.Token(); e != nil || tok != json.Delim('[') {
		return nil, nil, false
	}
	for d.More() {
		var v json.RawMessage
		if len(q.items) >= peerItemLimit || d.Decode(&v) != nil {
			return nil, nil, false
		}
		row, ok := peerObject(v)
		if !ok {
			return nil, nil, false
		}
		item := peerBatchItem{Kind: peerString(row["kind"])}
		switch item.Kind {
		case "file":
			item.Name = peerString(row["name"])
			if len(row) != 2 || !peerFileLabel(item.Name) || len(names) >= 5 {
				return nil, nil, false
			}
			names = append(names, item.Name)
		case "text":
			item.Target = peerString(row["target"])
			item.Text = peerString(row["text"])
			if len(row) != 3 || len(names) == 0 || !targetName.MatchString(item.Target) || !peerMessage(item.Text) {
				return nil, nil, false
			}
			if q.agent == "" {
				q.agent = item.Target
			}
		default:
			return nil, nil, false
		}
		q.items = append(q.items, item)
	}
	if tok, e := d.Token(); e != nil || tok != json.Delim(']') || len(names) == 0 {
		return nil, nil, false
	}
	return q, names, true
}

// BatchNames returns only the ordered references. Repeated names matter.
// An empty batch object has no names. No files are accessed.
func BatchNames(raw []byte) ([]string, bool) {
	_, names, ok := decodePeerBatch(raw)
	return names, ok
}
