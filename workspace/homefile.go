package workspace

import (
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"unicode/utf8"
)

const BridgeStatusLimit = 4096

var (
	ErrHomeMissing    = errors.New("missing")
	ErrHomeUnreadable = errors.New("unreadable")
	ErrHomeNotOurs    = errors.New("not-ours")
	ErrHomeConflict   = errors.New("文件发生变化")
	homePart          = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

// HomeSample is an observation supplied by a test. The parts of a logical
// path are validated, never converted to a path on the local machine.
type HomeSample struct {
	Data                                                []byte
	Missing, Linked, Unreadable, NonRegular, WrongOwner bool
}

func ValidHomeName(user string) bool { return commandID(user) || validUser(user) }

func validHomeParts(parts []string) bool {
	if len(parts) == 0 {
		return false
	}
	for _, p := range parts {
		if !homePart.MatchString(p) || p == "." || p == ".." {
			return false
		}
	}
	return true
}

func ReadHomeSample(user string, parts []string, s HomeSample, maxBytes int) ([]byte, error) {
	if !ValidHomeName(user) || !validHomeParts(parts) || maxBytes < 0 {
		return nil, ErrInvalid
	}
	switch {
	case s.Missing:
		return nil, ErrHomeMissing
	case s.Linked || s.Unreadable:
		return nil, ErrHomeUnreadable
	case s.NonRegular || s.WrongOwner || len(s.Data) > maxBytes:
		return nil, ErrHomeNotOurs
	}
	return slices.Clone(s.Data), nil
}

// BridgeStatus intentionally excludes messages, names and arbitrary fields.
// Pointer fields distinguish a missing observation from zero or false.
type BridgeStatus struct {
	ID          string  `json:"id,omitempty"`
	State       string  `json:"state"`
	Why         *string `json:"why"`
	Age         *int64  `json:"age"`
	Contacts    *int    `json:"contacts,omitempty"`
	Groups      *int    `json:"groups,omitempty"`
	ContactsBad bool    `json:"contactsBad,omitempty"`
	Manual      *bool   `json:"manual,omitempty"`
}

func smallCount(raw json.RawMessage) *int {
	var n *int
	if json.Unmarshal(raw, &n) != nil || n == nil || *n < 0 || *n > 16 {
		return nil
	}
	return n
}

// ParseBridgeStatus consumes a synthetic status document. A nil slice
// means absent. A present but empty or unreadable document means unknown.
func ParseBridgeStatus(raw []byte, now int64) BridgeStatus {
	if raw == nil {
		return BridgeStatus{State: "absent"}
	}
	out := BridgeStatus{State: "unknown"}
	var doc map[string]json.RawMessage
	if len(raw) > BridgeStatusLimit || !utf8.Valid(raw) || json.Unmarshal(raw, &doc) != nil || doc == nil {
		return out
	}
	var state, why string
	if json.Unmarshal(doc["state"], &state) == nil {
		switch state {
		case "starting", "running", "paused", "off", "no-window", "logged-out", "needs-calibration", "wrong-chat", "not-ready", "diag":
			out.State = state
		}
	}
	if json.Unmarshal(doc["why"], &why) == nil {
		switch why {
		case "no-orca", "many-orca", "bad-config", "bad-worktree", "bad-targets", "no-peers":
			out.Why = &why
		}
	}
	var updated *int64
	if json.Unmarshal(doc["updatedAt"], &updated) == nil && updated != nil {
		if *updated >= now {
			out.Age = new(int64)
		} else if *updated >= 0 || now <= math.MaxInt64+*updated {
			elapsed := now - *updated
			out.Age = &elapsed
		}
	}
	out.Contacts = smallCount(doc["contacts"])
	out.Groups = smallCount(doc["groups"])
	var manual *bool
	if json.Unmarshal(doc["manual"], &manual) == nil {
		out.Manual = manual
	}
	var bad bool
	if json.Unmarshal(doc["contactsBad"], &bad) == nil {
		out.ContactsBad = bad
	}
	return out
}

func checkedBridgeStatus(u *unit, raw []byte, now int64) (BridgeStatus, error) {
	if u == nil || u.retired() {
		return BridgeStatus{}, ErrNotFound
	}
	if u.Role != Comm {
		return BridgeStatus{}, ErrDenied
	}
	out := ParseBridgeStatus(raw, now)
	out.ID = u.ID
	return out, nil
}

func (m *Manager) WXBridgeStatus(id string, raw []byte, now int64) (BridgeStatus, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return checkedBridgeStatus(m.records[id], raw, now)
}

// PanelBridgeStatus mirrors the extra selection and age limit used on
// workspace cards. It omits the ID already present on the enclosing card.
func (m *Manager) PanelBridgeStatus(id string, raw []byte, now int64) *BridgeStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u := m.records[id]
	if u == nil || u.Role != Comm || u.State != "running" {
		return nil
	}
	out := ParseBridgeStatus(raw, now)
	if out.Age != nil && *out.Age >= 1_000_000_000 {
		out.Age = nil
	}
	return &out
}
