package wxbridge

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"unicode/utf8"
)

var (
	ErrStoreUnsafe  = errors.New("状态目录或文件不符合专用存储要求")
	ErrStoreBusy    = errors.New("状态目录已有写入者")
	ErrStoreLimit   = errors.New("状态数据超过容量限制")
	ErrStoreCorrupt = errors.New("状态 JSON 无效")
)

// Store owns a single, explicit offline state directory. Keep one instance
// open for the session. Its methods serialize changes across goroutines.
type Store struct {
	mu          sync.Mutex
	root        *os.Root
	guard       *os.File
	marker, tmp string
	created     bool
	bridgeFiles bool
}

// Created reports whether this handle initialized an empty directory.
// It stays unchanged after writes or Close.
func (s *Store) Created() bool { return s.created }

// OpenStore creates a private directory or reopens a marked store.
// It never searches an account directory or consults environment settings.
func OpenStore(dir string) (*Store, error) {
	return openStore(dir, false)
}

func openStore(dir string, bridgeFiles bool) (*Store, error) {
	root, err := openStoreDir(dir)
	if err != nil {
		return nil, err
	}
	s := &Store{root: root, bridgeFiles: bridgeFiles}
	if err = s.prepare(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the operating system writer lock. It is idempotent.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	if s.guard != nil {
		err = s.guard.Close()
		s.guard = nil
	}
	if s.root != nil {
		err = errors.Join(err, s.root.Close())
		s.root = nil
	}
	return err
}

// Save atomically replaces one JSON document. A name used for an exclusive
// byte or text file cannot later be overwritten through this method.
func (s *Store) Save(name string, value any) error {
	if !validStoreKey(name) {
		return ErrStoreUnsafe
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.write(name, "json", raw)
}

// Load distinguishes a missing record (os.ErrNotExist) from corrupt JSON.
func (s *Store) Load(name string, dst any) error {
	raw, err := s.read(name, true)
	if err != nil {
		return err
	}
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return ErrStoreCorrupt
	}
	return json.Unmarshal(raw, dst)
}

// WriteBytes and WriteText create new records exclusively.
func (s *Store) WriteBytes(name string, data []byte) error { return s.write(name, "blob", data) }
func (s *Store) WriteText(name, text string) error {
	if !utf8.ValidString(text) {
		return ErrStoreUnsafe
	}
	return s.WriteBytes(name, []byte(text))
}
func (s *Store) ReadBytes(name string) ([]byte, error) { return s.read(name, false) }

func (s *Store) read(name string, jsonOnly bool) ([]byte, error) {
	if !validStoreKey(name) {
		return nil, ErrStoreUnsafe
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	manifest, err := s.inspect(false)
	if err != nil {
		return nil, err
	}
	kind, known := manifest.Files[name]
	if !known {
		return nil, os.ErrNotExist
	}
	if jsonOnly && kind != "json" {
		return nil, ErrStoreUnsafe
	}
	return s.contents(name, storeLimit)
}

func (s *Store) write(name, kind string, raw []byte) error {
	if !validStoreKey(name) {
		return ErrStoreUnsafe
	}
	if len(raw) > storeLimit {
		return ErrStoreLimit
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeLocked(name, kind, raw)
}

// The caller holds mu and has already validated the key and payload size.
func (s *Store) writeLocked(name, kind string, raw []byte) error {
	manifest, err := s.inspect(false)
	if err != nil {
		return err
	}
	previous, known := manifest.Files[name]
	if known && previous != kind {
		return os.ErrExist
	}
	if !known {
		for key := range manifest.Files {
			if strings.EqualFold(key, name) {
				return os.ErrExist
			}
		}
		manifest.Files[name] = kind
		index, err := json.Marshal(manifest)
		if err != nil {
			return err
		}
		if len(index) > indexLimit {
			return ErrStoreLimit
		}
		if err = s.replace(storeIndex, index); err != nil {
			return err
		}
	}
	if kind == "json" {
		return s.replace(name, raw)
	}
	if err = s.create(name, raw); err != nil {
		return err
	}
	return storeSyncDir(s.root)
}

func (s *Store) create(name string, raw []byte) error {
	f, err := s.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		s.root.Remove(name)
	}
	return err
}

func (s *Store) replace(name string, raw []byte) error {
	if err := s.create(s.tmp, raw); err != nil {
		return err
	}
	// Never rename over a directory, a link or a shared regular file.
	if old, e := s.regular(name, os.O_RDONLY); e == nil {
		old.Close()
	} else if !errors.Is(e, os.ErrNotExist) {
		s.root.Remove(s.tmp)
		return e
	}
	if err := s.root.Rename(s.tmp, name); err != nil {
		s.root.Remove(s.tmp)
		return err
	}
	return storeSyncDir(s.root)
}
