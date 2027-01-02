package wxbridge

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"unicode/utf8"
)

// WatchRoster is one private control observation, never a desktop heartbeat.
// Local is true only when the contacts leaf is absent in the selected directory.
// The zero value permits neither fallback to old names nor an idle diagnosis.
type WatchRoster struct {
	Contacts            []string
	Local, NoPeers, Off bool
	missingControl      bool
	signature           [sha256.Size]byte
}

type watchRead uint8

const (
	readStatus watchRead = iota
	readLaunch
	readActive
	readIdle
)

// StatusRoster never applies mode requests, even when one is pending.
func (s *Store) StatusRoster(control string) (WatchRoster, error) {
	return s.watchControl(control, readStatus)
}

// PollModeRequest reads the same roster used by the worker. Only an active
// tick may consume a sequence. Later local overrides retain the receipt.
func (s *Store) PollModeRequest(control string) (WatchRoster, error) {
	return s.watchControl(control, readLaunch)
}

func (s *Store) watchControl(control string, phase watchRead) (WatchRoster, error) {
	var state WatchRoster
	if !filepath.IsAbs(control) {
		return state, ErrStoreUnsafe
	}
	dir, err := walkStoreDir(control, false)
	if errors.Is(err, os.ErrNotExist) {
		state.missingControl = true
		return state, nil
	}
	if err != nil {
		return state, err
	}
	defer dir.Close()
	d, err := dir.Open(".")
	if err != nil {
		return state, err
	}
	defer d.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.root == nil {
		return state, os.ErrClosed
	}
	local, err := s.root.Stat(".")
	if err != nil {
		return state, err
	}
	selected, err := d.Stat()
	if err != nil || os.SameFile(local, selected) {
		return state, ErrStoreUnsafe
	}
	if _, err = dir.Lstat("off"); !errors.Is(err, os.ErrNotExist) {
		state.Off = err == nil
		return state, err
	}
	// An empty control directory was also used as an off-switch in older
	// snapshots. No control file is read when falling back to the local list.
	_, err = dir.Lstat("contacts.json")
	if errors.Is(err, os.ErrNotExist) {
		state.Local = true
		if phase == readStatus {
			return state, nil
		}
	} else if err != nil {
		return state, err
	}
	if err := storePrivateDir(d, false); err != nil {
		return state, err
	}
	if !state.Local {
		raw, err := (&Store{root: dir}).contents("contacts.json", 64<<10)
		if err != nil {
			return state, err
		}
		if utf8.RuneCount(raw) > 16384 {
			return state, ErrStoreLimit
		}
		root := connectionObject(raw)
		for key, value := range root {
			switch key {
			case "private", "group":
				if string(value) != "false" && string(value) != "true" {
					return state, ErrStoreCorrupt
				}
			case "contacts", "groups":
			default:
				return state, ErrStoreCorrupt
			}
		}
		cfg, listed := basicConnection(ConnectionInput{Contacts: raw}, nil)
		// !listed means a fallback contact, never an authorized roster.
		// Otherwise ContactsBad only describes discarded groups. As in
		// run.basic_config, a valid private contact keeps the worker active.
		if !listed || (cfg.ContactsBad && cfg.Contact == "") {
			return state, ErrStoreCorrupt
		}
		for _, peer := range cfg.Peers {
			if peer.Kind != "group" {
				state.Contacts = append(state.Contacts, peer.Name)
			}
		}
		state.NoPeers = len(cfg.Peers) == 0
		if phase != readStatus {
			// Python opens contacts.json as text. CRLF and bare CR both
			// become LF. Retain only the digest in memory, never on disk.
			if bytes.IndexByte(raw, '\r') >= 0 {
				raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
				raw = bytes.ReplaceAll(raw, []byte("\r"), []byte("\n"))
			}
			state.signature = sha256.Sum256(raw)
		}
	}
	// run.idle never applies a mode, even on the tick detecting a change.
	// Bridge.tick applies it before its periodic configuration check.
	if phase == readStatus || phase == readIdle || phase == readLaunch && state.NoPeers {
		return state, nil
	}
	return state, s.applyModeLocked(dir)
}

// The lock spans comparison of the sequence and both local writes.
func (s *Store) applyModeLocked(dir *os.Root) error {
	mode, seq, ok := readModeRequest(dir)
	if !ok {
		return nil
	}
	index, err := s.inspect(false)
	if err != nil {
		return err
	}
	switch index.Files["modeseq.json"] {
	case "json":
		if _, last, valid := readModeDocument(s.root, "modeseq.json"); valid && seq <= last {
			return nil
		}
	case "":
	default:
		return ErrStoreUnsafe
	}
	// These are deliberately separate commits. If the second fails the
	// pause change remains visible and the same request is still eligible.
	if err := s.setPausedLocked(mode == "manual"); err != nil {
		return err
	}
	return s.writeLocked("modeseq.json", "json", modeReceipt(seq))
}
