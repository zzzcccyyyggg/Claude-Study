package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"
)

// The gate publishes data, never socket paths. Only numbered sockets can
// participate in a station lookup. The presentation also covers empty slots.
type stationView struct {
	Slot    int     `json:"slot"`
	Paired  bool    `json:"paired"`
	Label   string  `json:"label"`
	Expires *string `json:"expires"`
	Expired bool    `json:"expired"`
	Online  bool    `json:"online"`
	Paused  bool    `json:"paused"`
	Current bool    `json:"current"`
}

type stationCatalog struct {
	Mode      string        `json:"mode"`
	Max       int           `json:"max"`
	Current   int           `json:"current"`
	Stations  []stationView `json:"stations"`
	paired    int
	published bool
	canProbe  bool
	canSearch bool
}

func readStationFile(path string, limit int64) ([]byte, error) {
	invalid := errors.New("站点文件无效")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, invalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if current, err := f.Stat(); err != nil || !os.SameFile(info, current) {
		return nil, invalid
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit || !utf8.Valid(raw) {
		return nil, invalid
	}
	return raw, nil
}

func loadStationCatalog(base string) *stationCatalog {
	if !filepath.IsAbs(base) || filepath.Clean(base) != base {
		return nil
	}
	raw, err := readStationFile(filepath.Join(filepath.Dir(base), "stations.json"), 1<<20)
	if err != nil {
		return nil
	}
	return parseStationCatalog(raw)
}

// Unmarshal would silently choose the last duplicate field and accept
// case-insensitive aliases. Retain exact keys when deciding if an error
// permits a retry, or if a published station may be searched.
func exactPCFields(raw []byte, names ...string) (map[string]json.RawMessage, bool) {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if start, _ := d.Token(); start != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]json.RawMessage)
	clean := true
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		var value json.RawMessage
		if err != nil || !ok || d.Decode(&value) != nil {
			return nil, false
		}
		if !contains(names, name) || fields[name] != nil {
			clean = false
		}
		fields[name] = value
	}
	return fields, clean
}

func clearRefusal(raw []byte) bool {
	fields, clean := exactPCFields(raw, "code", "msg")
	return clean && fields["code"] != nil && string(fields["msg"]) != "null"
}

const stationExpiry = "2006-01-02T15:04:05Z"

// Parse the same three-slot public inventory as pc. Invalid optional
// metadata can still be displayed but cannot expand a command's routing.
func parseStationCatalog(raw []byte) *stationCatalog {
	fields, clean := exactPCFields(raw, "mode", "max", "stations")
	var catalog stationCatalog
	if json.Unmarshal(fields["mode"], &catalog.Mode) != nil || catalog.Mode != "single" && catalog.Mode != "multi" ||
		json.Unmarshal(fields["max"], &catalog.Max) != nil || string(fields["max"]) == "null" {
		return nil
	}
	catalog.published = true
	clean = clean && catalog.Max >= 1 && catalog.Max <= 3
	catalog.Max = min(3, max(1, catalog.Max))
	count := catalog.Max
	var entries []json.RawMessage
	if json.Unmarshal(fields["stations"], &entries) != nil {
		return nil
	}
	var rows [4]stationView
	for _, entry := range entries {
		items, valid := exactPCFields(entry, "slot", "label", "expires", "expired")
		clean = clean && valid
		var n int
		if json.Unmarshal(items["slot"], &n) != nil || n < 1 || n > 3 || rows[n].Paired || string(items["paired"]) == "false" {
			clean = false
			continue
		}
		r := stationView{Slot: n, Paired: true}
		if label := items["label"]; label != nil {
			if json.Unmarshal(label, &r.Label) != nil || string(label) == "null" {
				clean = false
			}
			r.Label = pcDisplay(r.Label, 16)
		}
		if expired := items["expired"]; expired != nil {
			if json.Unmarshal(expired, &r.Expired) != nil || string(expired) == "null" {
				clean = false
			}
		}
		if expiry := items["expires"]; expiry != nil && string(expiry) != "null" {
			var stamp string
			if json.Unmarshal(expiry, &stamp) == nil && len(stamp) == len(stationExpiry) {
				if _, err := time.Parse(stationExpiry, stamp); err == nil {
					r.Expires = &stamp
				}
			}
			if r.Expires == nil {
				clean = false
			}
		}
		rows[n] = r
		catalog.paired++
		count = max(count, n)
	}
	for i := 1; i <= count; i++ {
		rows[i].Slot = i
		catalog.Stations = append(catalog.Stations, rows[i])
	}
	// Read-only ownership checks also apply when only one station can
	// accept work. Never widen the search for a task to single mode.
	catalog.canProbe = clean && catalog.paired > 1 && count <= catalog.Max
	catalog.canSearch = catalog.canProbe && catalog.Mode == "multi"
	return &catalog
}

func (p *stationCatalog) row(n int) stationView {
	if n >= 1 && n <= len(p.Stations) {
		return p.Stations[n-1]
	}
	return stationView{Slot: n}
}

func (s stationView) searchable(now time.Time) bool {
	if !s.Paired || s.Expired {
		return false
	}
	if s.Expires == nil {
		return true
	}
	expiry, err := time.Parse(stationExpiry, *s.Expires)
	return err == nil && now.Before(expiry)
}
