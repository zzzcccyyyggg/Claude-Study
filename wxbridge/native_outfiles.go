package wxbridge

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

// NativeSent represents one global sent.json entry. An empty SHA256
// describes a baseline or a skipped file whose contents were never read.
// Such an entry suppresses matching metadata only, never other contents.
type NativeSent struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	MTimeNS int64  `json:"mtime_ns"`
	SHA256  string `json:"sha256"`
}

// NativeGot belongs to one recipient. T is integer wall time in seconds.
type NativeGot struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	T      int64  `json:"t"`
}

const nativeLogLimit = 512 << 10

// Do not let JSON's permissive struct decoding merge names, accept
// duplicate keys or silently convert null into a valid zero timestamp.
func nativeRows(raw []byte, limit int, fn func(map[string]json.RawMessage) bool) error {
	if len(raw) > nativeLogLimit || !utf8.Valid(raw) || !json.Valid(raw) {
		return ErrStoreUnsafe
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if token, err := dec.Token(); err != nil || token != json.Delim('[') {
		return ErrStoreUnsafe
	}
	for dec.More() {
		var item json.RawMessage
		if limit <= 0 || dec.Decode(&item) != nil {
			return ErrStoreUnsafe
		}
		limit--
		fields := make(map[string]json.RawMessage)
		err := slotObject(item, func(k string, v json.RawMessage) error {
			fields[k] = v
			return nil
		})
		if err != nil || !fn(fields) {
			return ErrStoreUnsafe
		}
	}
	return nil
}

func nativeNumber(raw json.RawMessage, n *int64) bool {
	return len(raw) > 0 && raw[0] >= '0' && raw[0] <= '9' && json.Unmarshal(raw, n) == nil
}

func nativeTimeOK(seconds int64) bool { return seconds >= 0 && seconds < 253402300800 }

func nativeDigest(s string) ([32]byte, bool) {
	var out [sha256.Size]byte
	if len(s) != hex.EncodedLen(len(out)) || strings.ToLower(s) != s {
		return out, false
	}
	_, err := hex.Decode(out[:], []byte(s))
	return out, err == nil
}

// Match the store's one-space-indented UTF-8 representation.
func encodeNativeRows(rows any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", " ")
	enc.SetEscapeHTML(false)
	if enc.Encode(rows) != nil || buf.Len()-1 > nativeLogLimit {
		return nil, ErrStoreLimit
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}), nil
}

func validSent(v NativeSent) bool {
	_, ok := nativeDigest(v.SHA256)
	return nativeSafeName(v.Name) && v.Size >= 0 && v.MTimeNS >= 0 && (v.SHA256 == "" || ok)
}

func EncodeNativeSent(rows []NativeSent) ([]byte, error) {
	if len(rows) > 500 {
		return nil, ErrStoreLimit
	}
	type saved struct {
		Name    string  `json:"name"`
		Size    int64   `json:"size"`
		MTimeNS int64   `json:"mtime_ns"`
		SHA256  *string `json:"sha256"`
	}
	out := make([]saved, 0, len(rows))
	for _, v := range rows {
		if !validSent(v) {
			return nil, ErrStoreUnsafe
		}
		r := saved{Name: v.Name, Size: v.Size, MTimeNS: v.MTimeNS}
		if v.SHA256 != "" {
			r.SHA256 = &v.SHA256
		}
		out = append(out, r)
	}
	return encodeNativeRows(out)
}

func DecodeNativeSent(raw []byte) ([]NativeSent, error) {
	rows := []NativeSent{}
	err := nativeRows(raw, 500, func(f map[string]json.RawMessage) bool {
		v := NativeSent{Name: peerString(f["name"])}
		if len(f) != 4 || !nativeNumber(f["size"], &v.Size) || !nativeNumber(f["mtime_ns"], &v.MTimeNS) {
			return false
		}
		if string(f["sha256"]) != "null" {
			v.SHA256 = peerString(f["sha256"])
			if v.SHA256 == "" {
				return false
			}
		}
		if !validSent(v) {
			return false
		}
		rows = append(rows, v)
		return true
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func validGot(v NativeGot) bool {
	_, ok := nativeDigest(v.SHA256)
	return ok && nativeTimeOK(v.T) && nativeSafeName(v.Name)
}

func EncodeNativeGot(rows []NativeGot) ([]byte, error) {
	if len(rows) > 100 {
		return nil, ErrStoreLimit
	}
	for _, v := range rows {
		if !validGot(v) {
			return nil, ErrStoreUnsafe
		}
	}
	if rows == nil {
		rows = []NativeGot{}
	}
	return encodeNativeRows(rows)
}

func DecodeNativeGot(raw []byte) ([]NativeGot, error) {
	rows := []NativeGot{}
	err := nativeRows(raw, 100, func(f map[string]json.RawMessage) bool {
		v := NativeGot{Name: peerString(f["name"]), SHA256: peerString(f["sha256"])}
		if len(f) != 3 || !nativeNumber(f["t"], &v.T) || !validGot(v) {
			return false
		}
		rows = append(rows, v)
		return true
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// LoadNativeSent restores the content part of the ledger. The directory
// scanner receives the full metadata including rows with no digest.
func (o *Outbound) LoadNativeSent(rows []NativeSent) error {
	if len(rows) > 500 {
		return ErrStoreLimit
	}
	// Metadata-only rows still count toward the ledger's FIFO bound.
	// The zero stamp cannot match a valid attachment (its name is empty).
	seen := make([]fileStamp, len(rows))
	for i, v := range rows {
		if !validSent(v) {
			return ErrStoreUnsafe
		}
		if v.SHA256 != "" {
			sum, _ := nativeDigest(v.SHA256)
			seen[i] = fileStamp{v.Name, sum}
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.seen = seen
	return nil
}

func (o *Outbound) NativeGot(peer string) []NativeGot {
	o.mu.Lock()
	defer o.mu.Unlock()
	rows := make([]NativeGot, 0, len(o.recent[peer]))
	for _, r := range o.recent[peer] {
		rows = append(rows, NativeGot{r.stamp.name, hex.EncodeToString(r.stamp.sum[:]), r.at.Unix()})
	}
	return rows
}

func (o *Outbound) LoadNativeGot(peer string, rows []NativeGot) error {
	if !validLabel(peer) || len(rows) > 100 {
		return ErrStoreUnsafe
	}
	fresh := make([]remembered, 0, len(rows))
	for _, v := range rows {
		if !validGot(v) {
			return ErrStoreUnsafe
		}
		sum, _ := nativeDigest(v.SHA256)
		fresh = append(fresh, remembered{fileStamp{v.Name, sum}, time.Unix(v.T, 0).UTC()})
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.recent == nil {
		o.recent = map[string][]remembered{}
	}
	if len(fresh) == 0 {
		delete(o.recent, peer)
	} else {
		o.recent[peer] = fresh
	}
	return nil
}

type nativeFileRow struct {
	T      int64  `json:"t"`
	Dir    string `json:"dir"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

func (r nativeFileRow) valid() bool {
	return nativeTimeOK(r.T) && (r.Dir == "in" || r.Dir == "out") && statusText[r.Status] != "" &&
		(nativeSafeName(r.Name) || r.Dir == "out" && r.Status == "not-found" && NestedMissingLabel(r.Name))
}

func (j *FileJournal) NativeFiles() ([]byte, error) {
	rows := []nativeFileRow{}
	if j != nil {
		for _, v := range j.entries {
			r := nativeFileRow{v.at, "out", v.name, v.status}
			if v.incoming {
				r.Dir = "in"
			}
			if !r.valid() {
				return nil, ErrStoreUnsafe
			}
			rows = append(rows, r)
		}
	}
	return encodeNativeRows(rows)
}

// LoadNativeFiles replaces the journal only after every row was checked.
func (j *FileJournal) LoadNativeFiles(raw []byte) error {
	var next FileJournal
	err := nativeRows(raw, 30, func(f map[string]json.RawMessage) bool {
		v := nativeFileRow{Dir: peerString(f["dir"]), Name: peerString(f["name"]), Status: peerString(f["status"])}
		return len(f) == 4 && nativeNumber(f["t"], &v.T) && v.valid() &&
			next.Record(time.Unix(v.T, 0), v.Dir == "in", v.Name, v.Status)
	})
	if err != nil {
		return err
	}
	*j = next
	return nil
}
