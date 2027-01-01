package vmagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"wscompute/vmproto"
)

// APTState is the original state.json record. Packages are remembered
// selections, not proof that dpkg currently reports them installed.
type APTState = aptState

var errAPTRecord = errors.New("apt 软件包记录损坏")

// Recovery consumes files after saving their contents. Refuse ambiguous
// objects or unknown fields instead of silently losing information on save.
func decodeAPTRecord(data []byte, v any) error {
	if len(data) > maxToolFile || !utf8.Valid(data) || !json.Valid(data) {
		return errAPTRecord
	}
	keys := json.NewDecoder(bytes.NewReader(data))
	if token, err := keys.Token(); err != nil || token != json.Delim('{') {
		return errAPTRecord
	}
	seen := make(map[string]bool)
	for keys.More() {
		token, err := keys.Token()
		key, ok := token.(string)
		key = strings.ToLower(key)
		if err != nil || !ok || seen[key] || keys.Decode(new(json.RawMessage)) != nil {
			return errAPTRecord
		}
		seen[key] = true
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil {
		return errAPTRecord
	}
	return nil
}

func validAPTNames(groups ...[]string) bool {
	for _, names := range groups {
		for _, name := range names {
			if !vmproto.ValidAptPackage(name) {
				return false
			}
		}
	}
	return true
}

// DecodeAPTState reads an in-memory copy of the guest's state.json only.
func DecodeAPTState(data []byte) (APTState, error) {
	var s aptState
	if err := decodeAPTRecord(data, &s); err != nil {
		return aptState{}, err
	}
	if s.Removing != "" && !vmproto.ValidAptPackage(s.Removing) {
		return aptState{}, errors.New("apt 删除记录损坏")
	}
	if !validAPTNames(s.Packages, s.Pending, s.Failed) {
		return aptState{}, errors.New("apt 软件包记录含无效包名")
	}
	return s, nil
}

func (s *aptState) applyOwnerEvent(data []byte) error {
	var event ownerAptChange
	// OwnerAptHook only publishes a change if at least one list is nonempty.
	if decodeAPTRecord(data, &event) != nil || len(event.Add)+len(event.Remove) == 0 ||
		!validAPTNames(event.Add, event.Remove) {
		return errors.New("root 终端软件包记录无效")
	}
	s.Packages = aptUnion(s.Packages, event.Add)
	if len(event.Remove) == 0 {
		return nil
	}
	// Removal wins within one event. An in-flight removal is reconciled
	// separately against dpkg status and must not be cleared by this pass.
	removed := make(map[string]bool, len(event.Remove))
	for _, name := range event.Remove {
		removed[name] = true
	}
	drop := func(name string) bool { return removed[name] }
	s.Packages = slices.DeleteFunc(s.Packages, drop)
	s.Pending = slices.DeleteFunc(s.Pending, drop)
	s.Failed = slices.DeleteFunc(s.Failed, drop)
	if len(s.Failed) == 0 {
		s.Reason = ""
	}
	return nil
}

// RecoverOfflineAPT applies the copied owner's events in a private, explicit
// Linux guest fixture. guest must contain a synthetic home directory. This
// is independent of tools-fixture.json and never starts a package manager.
func RecoverOfflineAPT(ctx context.Context, guest *os.Root) (APTState, error) {
	if ctx == nil || guest == nil {
		return aptState{}, os.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return aptState{}, err
	}
	return recoverOfflineAPT(ctx, guest)
}
