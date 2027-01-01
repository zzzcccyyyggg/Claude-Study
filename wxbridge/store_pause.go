package wxbridge

import (
	"encoding/json"
	"errors"
	"os"
	"unicode/utf8"
)

// Paused checks the same presence-based marker as the deployment. Older
// offline sessions used pause.json. Once the marker has been registered,
// its absence means automatic mode even if a legacy snapshot remains.
func (s *Store) Paused() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	manual, _, err := s.pauseState()
	return manual, err
}

func (s *Store) pauseState() (manual, legacy bool, err error) {
	index, err := s.inspect(false)
	if err != nil {
		return false, false, err
	}
	if kind, ok := index.Files["pause"]; ok {
		if kind != "blob" {
			return false, false, ErrStoreUnsafe
		}
		manual, err = modePresent(s.root, "pause", os.O_RDONLY)
		return manual, false, err
	}
	switch index.Files["pause.json"] {
	case "":
		return false, false, nil
	case "json":
	default:
		return false, false, ErrStoreUnsafe
	}
	raw, err := s.contents("pause.json", indexLimit)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	var doc struct {
		Manual bool `json:"manual"`
	}
	if !utf8.Valid(raw) || json.Unmarshal(raw, &doc) != nil {
		return false, false, ErrStoreCorrupt
	}
	return doc.Manual, true, nil
}

// SetPaused updates only the local marker. Repeated on/off calls leave
// existing file contents and the management sequence untouched.
func (s *Store) SetPaused(manual bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setPausedLocked(manual)
}

func (s *Store) setPausedLocked(manual bool) error {
	was, legacy, err := s.pauseState()
	if err != nil || was == manual {
		return err
	}
	if manual {
		return s.writeLocked("pause", "blob", nil)
	}
	if legacy {
		return s.writeLocked("pause.json", "json", []byte(`{"manual":false}`))
	}
	if err := s.root.Remove("pause"); err != nil {
		return err
	}
	return storeSyncDir(s.root)
}
