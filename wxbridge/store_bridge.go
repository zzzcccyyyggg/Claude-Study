package wxbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// BridgeStore owns a dedicated offline replica of the files inside
// .wxbridge. A different marker keeps it separate from the strict, flat
// session store. Never select an account or expand a home implicitly.
type BridgeStore struct{ owner *Store }

func OpenBridgeStore(dir string) (*BridgeStore, error) {
	s, err := openStore(dir, true)
	if err != nil {
		return nil, err
	}
	return &BridgeStore{owner: s}, nil
}

func (b *BridgeStore) Close() error { return b.owner.Close() }

// StoreStamp uses the caller's clock and location, including for epoch zero.
func StoreStamp(now time.Time) string { return now.Format("20060102-150405") }

const bridgeStoreEntries = 4096

// Lower-casing alone misses aliases such as the long s. Use the smallest
// member of each Unicode simple-fold cycle for directory collision checks.
func storeFold(r rune) rune {
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return next
		}
		r = next
	}
}

// Queue and peer records follow the existing transfer grammar. Local-only
// records are not thereby made transferable or eligible for delivery.
func bridgeRecord(dir, leaf string, folder bool) bool {
	if !validTreeLeaf(leaf) || strings.HasPrefix(leaf, ".") {
		return false
	}
	if treeEntry(path.Join(".wxbridge", dir), leaf, folder) {
		return true
	}
	peer := dir == "." || path.Dir(dir) == "peers" && peerFolder.MatchString(path.Base(dir))
	if peer {
		if folder {
			return leaf == "held" || leaf == "unsent" || leaf == "shots"
		}
		return leaf == "agents.json"
	}
	switch path.Base(dir) {
	case "held", "unsent", "shots":
		return !folder && nativeSafeName(leaf)
	}
	return false
}

func bridgeRecordKind(name string) string {
	if !fs.ValidPath(name) || len(name) > 512 || !bridgeRecord(path.Dir(name), path.Base(name), false) {
		return ""
	}
	for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
		if !bridgeRecord(path.Dir(parent), path.Base(parent), true) {
			return ""
		}
	}
	switch path.Base(path.Dir(name)) {
	case "held", "unsent", "shots", "outbox":
		return "blob"
	}
	if name == "pause" || strings.HasPrefix(name, "xfer/out/") {
		return "blob"
	}
	return "json"
}

// Every directory is opened component by component. No untrusted slash-
// delimited path is handed to a file operation.
func (s *Store) bridgeParent(key string, create bool) (*Store, error) {
	r, err := s.root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	parts := strings.Split(key, "/")
	for _, part := range parts[:len(parts)-1] {
		child, err := walkStoreStep(r, part, create)
		r.Close()
		if err != nil {
			return nil, err
		}
		info, err := child.Stat(".")
		if err != nil || !privateArchiveDir(child, info) {
			child.Close()
			return nil, ErrStoreUnsafe
		}
		r = child
	}
	return &Store{root: r, tmp: s.tmp}, nil
}

func (s *Store) inspectBridgeFiles(recoverTemp bool) (storeManifest, error) {
	index := storeManifest{Marker: s.marker, Files: map[string]string{}}
	left := bridgeStoreEntries
	var pending []string
	seen := make(map[string]bool)
	var visit func(*os.Root, string) error
	visit = func(root *os.Root, dir string) error {
		d, err := root.Open(".")
		if err != nil {
			return err
		}
		defer d.Close()
		if err = storePrivateDir(d, false); err != nil {
			return err
		}
		names, err := d.Readdirnames(left + 1)
		if err != nil && err != io.EOF {
			return err
		}
		left -= len(names)
		if left < 0 {
			return ErrStoreLimit
		}
		for _, leaf := range names {
			if dir == "." && leaf == storeMarker {
				continue
			}
			key := path.Join(dir, leaf)
			folded := strings.Map(storeFold, key)
			if seen[folded] {
				return ErrStoreUnsafe
			}
			seen[folded] = true
			info, err := root.Lstat(leaf)
			if err != nil || storeLink(info) {
				return ErrStoreUnsafe
			}
			if info.IsDir() {
				if !bridgeRecord(dir, leaf, true) {
					return ErrStoreUnsafe
				}
				index.Files[key] = "dir"
				child, err := walkStoreStep(root, leaf, false)
				if err != nil {
					return err
				}
				err = visit(child, key)
				child.Close()
				if err != nil {
					return err
				}
				continue
			}
			if recoverTemp && leaf == s.tmp {
				pending = append(pending, key)
			} else {
				kind := bridgeRecordKind(key)
				if kind == "" {
					return ErrStoreUnsafe
				}
				index.Files[key] = kind
			}
			f, err := (&Store{root: root}).regular(leaf, os.O_RDONLY)
			if err != nil {
				return err
			}
			f.Close()
		}
		return nil
	}
	if err := visit(s.root, "."); err != nil {
		return index, err
	}
	for _, key := range pending {
		dir, err := s.bridgeParent(key, false)
		if err != nil {
			return index, err
		}
		err = dir.root.Remove(s.tmp)
		if err == nil {
			err = storeSyncDir(dir.root)
		}
		dir.root.Close()
		if err != nil {
			return index, err
		}
	}
	return index, nil
}

func (b *BridgeStore) record(name, kind string, fn func(*Store, string, bool) error) error {
	got := bridgeRecordKind(name)
	if got == "" || kind != "" && kind != got {
		return ErrStoreUnsafe
	}
	s := b.owner
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.inspect(false)
	if err != nil {
		return err
	}
	// A successful write must still be readable after restart. Reserve
	// space for the root marker and one interrupted atomic replacement.
	entries := len(index.Files) + 2
	for key := name; key != "."; key = path.Dir(key) {
		if index.Files[key] != "" {
			continue
		}
		entries++
		for prior := range index.Files {
			if strings.EqualFold(prior, key) {
				return ErrStoreUnsafe
			}
		}
	}
	if entries > bridgeStoreEntries {
		return ErrStoreLimit
	}
	dir, err := s.bridgeParent(name, true)
	if err != nil {
		return err
	}
	defer dir.root.Close()
	return fn(dir, path.Base(name), index.Files[name] != "")
}

// LoadOr returns the supplied fallback for missing or malformed JSON.
// Unsafe paths, link substitutions and limits are never treated as absence.
func (b *BridgeStore) LoadOr(name string, fallback any) (any, error) {
	var value any
	err := b.record(name, "json", func(dir *Store, leaf string, exists bool) error {
		if !exists {
			value = fallback
			return nil
		}
		raw, err := dir.contents(leaf, storeLimit)
		if errors.Is(err, os.ErrNotExist) {
			value = fallback
			return nil
		}
		if err != nil {
			return err
		}
		if !utf8.Valid(raw) || !json.Valid(raw) {
			value = fallback
			return nil
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		return dec.Decode(&value)
	})
	return value, err
}

// Keep literal backslash pairs unchanged while undoing Go's JavaScript
// escaping of two separators that Python stores directly in UTF-8.
var bridgeJSONSeparators = strings.NewReplacer(`\\`, `\\`, `\u2028`, "\u2028", `\u2029`, "\u2029")

// Save keeps literal UTF-8, one-space indentation and no trailing newline.
// The JSON replacement uses the same synced, private temporary file as Store.
func (b *BridgeStore) Save(name string, value any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(value); err != nil {
		return "", err
	}
	raw := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	if bytes.Contains(raw, []byte(`\u202`)) {
		raw = []byte(bridgeJSONSeparators.Replace(string(raw)))
	}
	if len(raw) > storeLimit {
		return "", ErrStoreLimit
	}
	var result string
	err := b.record(name, "json", func(dir *Store, leaf string, _ bool) error {
		if err := dir.replace(leaf, raw); err != nil {
			return err
		}
		result = filepath.Join(dir.root.Name(), leaf)
		return nil
	})
	return result, err
}

// WriteText returns a basename for a reply. WriteBytes returns the full
// local staging path. Neither form can overwrite even an identical file.
func (b *BridgeStore) WriteText(name, text string) (string, error) {
	if !utf8.ValidString(text) {
		return "", ErrStoreUnsafe
	}
	if _, err := b.WriteBytes(name, []byte(text)); err != nil {
		return "", err
	}
	return path.Base(name), nil
}

func (b *BridgeStore) WriteBytes(name string, data []byte) (string, error) {
	if len(data) > storeLimit {
		return "", ErrStoreLimit
	}
	var result string
	err := b.record(name, "blob", func(dir *Store, leaf string, _ bool) error {
		if err := dir.create(leaf, data); err != nil {
			return err
		}
		if err := storeSyncDir(dir.root); err != nil {
			return err
		}
		result = filepath.Join(dir.root.Name(), leaf)
		return nil
	})
	return result, err
}

func (b *BridgeStore) ReadBytes(name string) ([]byte, error) {
	var raw []byte
	err := b.record(name, "", func(dir *Store, leaf string, _ bool) error {
		var err error
		raw, err = dir.contents(leaf, storeLimit)
		return err
	})
	return raw, err
}

func (b *BridgeStore) Exists(name string) (bool, error) {
	var found bool
	err := b.record(name, "", func(_ *Store, _ string, exists bool) error {
		found = exists
		return nil
	})
	return found, err
}

func (b *BridgeStore) Remove(name string) error {
	return b.record(name, "", func(dir *Store, leaf string, exists bool) error {
		if !exists {
			return nil
		}
		if err := dir.root.Remove(leaf); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		return storeSyncDir(dir.root)
	})
}

// A repeated touch must not truncate a pause file or change its mtime.
func (b *BridgeStore) Touch(name string) error {
	return b.record(name, "", func(dir *Store, leaf string, exists bool) error {
		if exists {
			return nil
		}
		if err := dir.create(leaf, nil); err != nil {
			return err
		}
		return storeSyncDir(dir.root)
	})
}
