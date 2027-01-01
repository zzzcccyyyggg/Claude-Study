package wxbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"
)

// PeerSlotFiles contains the two independent file bodies. Neither member is
// a path. Absent members start with no known names and the next number 1.
type PeerSlotFiles struct {
	Peers  json.RawMessage `json:"peers,omitempty"`
	Groups json.RawMessage `json:"groups,omitempty"`
}

// PeerSlot describes one live route. Primary follows the roster, while Dir
// and Suffix follow the stable slot. Dir is a relative logical directory.
type PeerSlot struct {
	Name    string `json:"name"`
	Group   bool   `json:"group"`
	Primary bool   `json:"primary"`
	Slot    string `json:"slot"`
	Dir     string `json:"dir"`
	Suffix  string `json:"suffix"`
}

// RecipientProblem implements the two early exits of Bridge._drain_one.
// Pass the live slots only. An empty result still requires the usual
// per-message authorization and chat checks.
func RecipientProblem(peers []PeerSlot, to string) string {
	if to == "" {
		if len(peers) > 1 {
			return "no-recipient"
		}
		return ""
	}
	for _, p := range peers {
		if p.Name == to {
			return ""
		}
	}
	return "not-listed"
}

var errSlotFile = errors.New("invalid synthetic peer slot data")

// Keep imported numbers in the positive signed range, leaving headroom in
// the bridge's uint64 counter for subsequent in-memory roster changes.
const maxIssuedSlot = 1<<63 - 3 // allow a representable next value with headroom

func safeSlotName(s string) bool {
	return validLabel(s) && utf8.RuneCountInString(s) <= 32 && s != "." && s != ".." &&
		!strings.ContainsAny(s, "/\\") && !strings.ContainsRune(s, utf8.RuneError)
}

// Reading into a map first would lose the winner when two labels claim
// one slot. Repeated JSON keys are ambiguous and are rejected separately.
func slotObject(raw []byte, visit func(string, json.RawMessage) error) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return errSlotFile
	}
	keys := map[string]bool{}
	for d.More() {
		k, err := d.Token()
		name, ok := k.(string)
		if err != nil || !ok || keys[name] || len(keys) >= 1024 {
			return errSlotFile
		}
		keys[name] = true
		var val json.RawMessage
		if d.Decode(&val) != nil {
			return errSlotFile
		}
		if err = visit(name, val); err != nil {
			return err
		}
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') {
		return errSlotFile
	}
	return nil
}

// Python's int test rejects booleans and even integral-valued floats.
// A positive integer outside the supported range must not restart numbering.
func slotNumber(raw []byte) (uint64, error) {
	if len(raw) == 0 || raw[0] < '1' || raw[0] > '9' || bytes.ContainsAny(raw, "eE.") {
		return 0, nil
	}
	n, err := strconv.ParseUint(string(raw), 10, 63)
	if err != nil {
		return 0, errSlotFile
	}
	return n, nil
}

func readSlots(raw json.RawMessage) (labelSlots, error) {
	table := labelSlots{ids: make(map[string]uint64)}
	if len(raw) == 0 {
		return table, nil
	}
	if len(raw) > 64<<10 || !utf8.Valid(raw) || !json.Valid(raw) {
		return labelSlots{}, errSlotFile
	}
	used := map[uint64]bool{}
	err := slotObject(raw, func(key string, value json.RawMessage) error {
		switch key {
		case "slots":
			return slotObject(value, func(name string, v json.RawMessage) error {
				if !safeSlotName(name) {
					return errSlotFile
				}
				n, err := slotNumber(v)
				if err != nil {
					return err
				}
				if n > 0 && !used[n] {
					used[n] = true
					table.ids[name] = n
					table.last = max(table.last, n)
				}
				return nil
			})
		case "next":
			next, err := slotNumber(value)
			if err != nil {
				return err
			}
			if next > 0 {
				table.last = max(table.last, next-1)
			}
		}
		return nil
	})
	if err != nil || table.last > maxIssuedSlot {
		return labelSlots{}, errSlotFile
	}
	return table, nil
}

// NewFromControlWithSlots resolves a fresh bridge before any peer data is
// attached. Replacing the tables on a running bridge could relabel a queue.
// The supplied roster is the only source of authorization.
func NewFromControlWithSlots(raw []byte, files PeerSlotFiles) (*Bridge, error) {
	return ControlReader{}.NewWithSlots(raw, files)
}

func (reader ControlReader) NewWithSlots(raw []byte, files PeerSlotFiles) (*Bridge, error) {
	b, err := reader.New(raw)
	if err != nil {
		return nil, err
	}
	if b.privateSlots, err = readSlots(files.Peers); err != nil {
		return nil, err
	}
	if b.groupSlots, err = readSlots(files.Groups); err != nil {
		return nil, err
	}
	live := make(map[string]*route, len(b.routes))
	for _, p := range b.routes {
		if !safeSlotName(p.name) {
			return nil, errSlotFile
		}
		live[p.name] = p
		slots := &b.privateSlots
		if p.group() {
			slots = &b.groupSlots
		}
		p.suffix = slots.assign(p.name, p.group())
		if slots.last > maxIssuedSlot {
			return nil, errSlotFile
		}
	}
	b.privateSlots.trim(live, false)
	b.groupSlots.trim(live, true)
	return b, nil
}

func encodeSlots(table labelSlots) json.RawMessage {
	ids := table.ids
	if ids == nil {
		ids = map[string]uint64{}
	}
	raw, _ := json.Marshal(struct {
		Slots map[string]uint64 `json:"slots"`
		Next  uint64            `json:"next"`
	}{ids, table.last + 1})
	return raw
}

// ExportSlots includes retired names and both high-water marks. It returns
// independent snapshots; no user-supplied paths or filesystem operations.
func (b *Bridge) ExportSlots() PeerSlotFiles {
	b.mu.Lock()
	defer b.mu.Unlock()
	return PeerSlotFiles{Peers: encodeSlots(b.privateSlots), Groups: encodeSlots(b.groupSlots)}
}

// UniquePeerSlot reports an exact name in just one slot table, including
// retired names. Only the live roster can authorize a destination.
func (b *Bridge) UniquePeerSlot(name string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return (b.privateSlots.ids[name] != 0) != (b.groupSlots.ids[name] != 0)
}

// PeerSlots returns only the current roster, private contacts first. Inactive
// labels retained in the two files are never returned as live recipients.
func (b *Bridge) PeerSlots() []PeerSlot {
	b.mu.Lock()
	defer b.mu.Unlock()
	rows := make([]PeerSlot, 0, len(b.routes))
	for _, p := range b.routes {
		slot := strings.TrimPrefix(p.suffix, "-")
		dir := "peers/" + slot
		if slot == "" {
			slot = "1"
			dir = "."
		}
		rows = append(rows, PeerSlot{Name: p.name, Group: p.group(), Primary: p == b.admin, Slot: slot, Dir: dir, Suffix: p.suffix})
	}
	return rows
}
