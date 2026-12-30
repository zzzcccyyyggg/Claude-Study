package wxbridge

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	storeMarker = ".wxbridge-store"
	storeIndex  = ".wxbridge-index"
	storeMagic  = "wxbridge offline store v1\n"
	storeLimit  = 256 << 20
	indexLimit  = 1 << 20
)

var storeKey = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,119}$`)
var storeDevice = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\.|$)`)

func validStoreKey(name string) bool {
	return storeKey.MatchString(name) && !strings.HasSuffix(name, ".") && !storeDevice.MatchString(name)
}

// Walk components by directory handle. OpenRoot alone would follow links
// in the supplied directory name. Never inspect an unrelated subtree.
func openStoreDir(dir string) (*os.Root, error) {
	return walkStoreDir(dir, true)
}

func walkStoreDir(dir string, create bool) (*os.Root, error) {
	if dir == "" || !utf8.ValidString(dir) || filepath.Clean(dir) == "." ||
		strings.HasPrefix(filepath.ToSlash(dir), "//") || filepath.VolumeName(dir) != "" && !filepath.IsAbs(dir) {
		return nil, ErrStoreUnsafe
	}
	for _, p := range strings.Split(filepath.ToSlash(dir), "/") {
		if p == ".." {
			return nil, ErrStoreUnsafe
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	volume := filepath.VolumeName(abs)
	base := volume + string(filepath.Separator)
	if abs == base || len(volume) > 2 {
		return nil, ErrStoreUnsafe
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(abs, base), string(filepath.Separator)) {
		child, e := walkStoreStep(root, part, create)
		root.Close()
		if e != nil {
			return nil, e
		}
		root = child
	}
	return root, nil
}

func stepStoreDir(parent *os.Root, name string) (*os.Root, error) {
	return walkStoreStep(parent, name, true)
}

func walkStoreStep(parent *os.Root, name string, create bool) (*os.Root, error) {
	if name == "" || !filepath.IsLocal(name) || strings.Contains(name, ":") {
		return nil, ErrStoreUnsafe
	}
	info, err := parent.Lstat(name)
	if create && errors.Is(err, os.ErrNotExist) {
		if err = parent.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		info, err = parent.Lstat(name)
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || storeLink(info) {
		return nil, ErrStoreUnsafe
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := child.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		child.Close()
		return nil, ErrStoreUnsafe
	}
	return child, nil
}

func (s *Store) regular(name string, flags int) (*os.File, error) {
	before, err := s.root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || storeLink(before) {
		return nil, ErrStoreUnsafe
	}
	f, err := s.root.OpenFile(name, flags|storeOpenFlags, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) || !storePrivateFile(f, info) {
		f.Close()
		return nil, ErrStoreUnsafe
	}
	return f, nil
}

func (s *Store) contents(name string, limit int64) ([]byte, error) {
	f, err := s.regular(name, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, ErrStoreLimit
	}
	return raw, nil
}

func (s *Store) prepare() error {
	d, err := s.root.Open(".")
	if err != nil {
		return err
	}
	defer d.Close()
	names, err := d.Readdirnames(1)
	if err != nil && err != io.EOF {
		return err
	}
	fresh := len(names) == 0
	if !fresh {
		if _, err := s.root.Lstat(storeMarker); err != nil {
			return ErrStoreUnsafe
		}
	}
	s.created = fresh
	if err = storePrivateDir(d, fresh); err != nil {
		return err
	}
	if fresh {
		s.guard, err = s.root.OpenFile(storeMarker, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	} else {
		s.guard, err = s.regular(storeMarker, os.O_RDWR)
	}
	if err != nil {
		return err
	}
	if err = storeLock(s.guard); err != nil {
		return err
	}
	magic := storeMagic
	if s.bridgeFiles {
		magic = "wxbridge offline files v1\n"
	}
	if fresh {
		var id [16]byte
		rand.Read(id[:])
		s.marker = magic + hex.EncodeToString(id[:])
		if _, err = s.guard.WriteString(s.marker); err != nil {
			return err
		}
		if err = s.guard.Sync(); err != nil {
			return err
		}
		if err = storeSyncDir(s.root); err != nil {
			return err
		}
	} else {
		raw, err := io.ReadAll(io.LimitReader(s.guard, 256))
		if err != nil {
			return err
		}
		s.marker = string(raw)
		if !strings.HasPrefix(s.marker, magic) || len(s.marker) != len(magic)+32 {
			return ErrStoreUnsafe
		}
		if _, err := hex.DecodeString(s.marker[len(magic):]); err != nil {
			return ErrStoreUnsafe
		}
	}
	s.tmp = ".pending-" + s.marker[len(magic):]
	_, err = s.inspect(true)
	return err
}

// A previously empty directory is claimed with a marker. A small index
// records each permitted data name before the first write to that name.
type storeManifest struct {
	Marker string            `json:"store"`
	Files  map[string]string `json:"files"`
}

func (s *Store) inspect(recoverTemp bool) (storeManifest, error) {
	var index storeManifest
	if s.root == nil || s.guard == nil {
		return index, os.ErrClosed
	}
	marker, err := s.guard.Stat()
	if err != nil {
		return index, err
	}
	current, err := s.root.Lstat(storeMarker)
	if err != nil || !os.SameFile(marker, current) || storeLink(current) || !storePrivateFile(s.guard, marker) {
		return index, ErrStoreUnsafe
	}
	raw, err := s.contents(storeMarker, 256)
	if err != nil || string(raw) != s.marker {
		return index, ErrStoreUnsafe
	}
	if s.bridgeFiles {
		return s.inspectBridgeFiles(recoverTemp)
	}

	raw, err = s.contents(storeIndex, indexLimit)
	indexed := err == nil
	if errors.Is(err, os.ErrNotExist) {
		index = storeManifest{s.marker, map[string]string{}}
	} else if err != nil || json.Unmarshal(raw, &index) != nil || index.Marker != s.marker || index.Files == nil {
		return index, ErrStoreUnsafe
	} else {
		canonical, _ := json.Marshal(index)
		if !bytes.Equal(raw, canonical) {
			return index, ErrStoreUnsafe
		}
	}
	lower := make(map[string]bool)
	for key, kind := range index.Files {
		folded := strings.ToLower(key)
		if !validStoreKey(key) || lower[folded] || kind != "json" && kind != "blob" {
			return index, ErrStoreUnsafe
		}
		lower[folded] = true
	}
	d, err := s.root.Open(".")
	if err != nil {
		return index, err
	}
	defer d.Close()
	if err = storePrivateDir(d, false); err != nil {
		return index, err
	}
	names, err := d.Readdirnames(-1)
	if err != nil {
		return index, err
	}
	pending := false
	for _, name := range names {
		if name == storeMarker || name == storeIndex && indexed {
			continue
		}
		if name == s.tmp && recoverTemp {
			pending = true
		} else if index.Files[name] == "" {
			return index, ErrStoreUnsafe
		}
		f, e := s.regular(name, os.O_RDONLY)
		if e != nil {
			return index, e
		}
		f.Close()
	}
	if pending {
		if err = s.root.Remove(s.tmp); err != nil {
			return index, err
		}
		if err = storeSyncDir(s.root); err != nil {
			return index, err
		}
	}
	return index, nil
}
