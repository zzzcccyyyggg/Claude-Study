package wxbridge

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ArchiveStore owns one temporary communication area. Store labels are
// assigned by the caller after authorization, never derived from a path.
type ArchiveStore struct {
	mu       sync.Mutex
	now      func() time.Time
	root     *os.Root
	identity os.FileInfo
	folders  map[archiveFolder]*archiveDir
	serial   uint64
	house    Housekeeper
	closeErr error
}

type archiveFolder struct{ store, folder string }
type archiveDir struct {
	root     *os.Root
	leaf     string
	identity os.FileInfo
	files    map[string]archiveFile
}

type archiveFile struct {
	leaf     string
	identity os.FileInfo
	digest   [sha256.Size]byte
	modified time.Time
}

func validArchiveLabel(label string) bool {
	return validLabel(label) && len(label) <= 255 && !strings.HasPrefix(label, ".") &&
		!strings.HasSuffix(label, ".") && !strings.ContainsAny(label, "/\\")
}

func validArchiveFolder(key archiveFolder) bool {
	return validArchiveLabel(key.store) && (key.folder == "held" || key.folder == "outbox" || key.folder == "unsent")
}

// WriteText saves the complete UTF-8 text without adding a newline. Both
// text and binary writes are exclusive, including for identical retries.
func (a *ArchiveStore) WriteText(store, folder, name, text string) error {
	if len(text) > storeLimit {
		return ErrStoreLimit
	}
	if !utf8.ValidString(text) {
		return ErrStoreUnsafe
	}
	return a.WriteBytes(store, folder, name, []byte(text))
}

func (a *ArchiveStore) WriteBytes(store, folder, name string, data []byte) error {
	return a.writeBytes(store, folder, name, data, time.Time{})
}

// RestoreReply preserves the original cleanup deadline across a cold import.
func (a *ArchiveStore) RestoreReply(store, name string, data []byte, modified time.Time) error {
	if len(data) > 512<<10 {
		return ErrStoreLimit
	}
	if modified.IsZero() || modified.Unix() < 0 || !replyFileName.MatchString(name) ||
		len(data) == 0 || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return ErrStoreUnsafe
	}
	return a.writeBytes(store, "outbox", name, data, modified)
}

func (a *ArchiveStore) writeBytes(store, folder, name string, data []byte, modified time.Time) error {
	if len(data) > storeLimit {
		return ErrStoreLimit
	}
	key := archiveFolder{store, folder}
	if !validArchiveFolder(key) || !validArchiveLabel(name) {
		return ErrStoreUnsafe
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.check(); err != nil {
		return err
	}
	dir, err := a.folder(key, true)
	if err != nil {
		return err
	}
	if _, found := dir.files[name]; found {
		return os.ErrExist
	}
	record, err := dir.create(a.next("record"), data)
	if err != nil {
		return err
	}
	if modified.IsZero() {
		modified = a.now()
	}
	record.modified = modified
	dir.files[name] = record
	return nil
}

// Read returns a verified, independent copy. No caller-supplied string
// is ever passed to an operating system file primitive.
func (a *ArchiveStore) Read(store, folder, name string) ([]byte, error) {
	key := archiveFolder{store, folder}
	if !validArchiveFolder(key) || !validArchiveLabel(name) {
		return nil, ErrStoreUnsafe
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.check(); err != nil {
		return nil, err
	}
	dir, err := a.folder(key, false)
	if err != nil {
		return nil, err
	}
	rec, ok := dir.files[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return dir.read(rec)
}

// Remove is idempotent. It never deletes a replacement object in place
// of the record saved under this logical name.
func (a *ArchiveStore) Remove(store, folder, name string) error {
	key := archiveFolder{store, folder}
	if !validArchiveFolder(key) || !validArchiveLabel(name) {
		return ErrStoreUnsafe
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.check(); err != nil {
		return err
	}
	return a.remove(key, name)
}

func (a *ArchiveStore) remove(key archiveFolder, name string) error {
	dir, err := a.folder(key, false)
	if err == os.ErrNotExist {
		return nil
	}
	if err != nil {
		return err
	}
	if _, ok := dir.files[name]; !ok {
		return nil
	}
	return dir.remove(name)
}

// Revoke retires an entire scope, including all three folders. Even if a
// cleanup error is returned, this label can no longer read the old records.
func (a *ArchiveStore) Revoke(store string) error {
	if !validArchiveLabel(store) {
		return ErrStoreUnsafe
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.root == nil {
		return os.ErrClosed
	}
	return a.retire(store)
}

// Entries returns a metadata-only snapshot ordered by logical store,
// folder and record name. Logical timestamps survive deterministic replay.
func (a *ArchiveStore) Entries() []ArchiveItem {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.check() != nil {
		return nil
	}
	return a.entries()
}

func (a *ArchiveStore) entries() []ArchiveItem {
	rows := make([]ArchiveItem, 0)
	for key, dir := range a.folders {
		if !dir.attached(a.root) {
			continue
		}
		for name, rec := range dir.files {
			// A replaced file or a symbolic link must never displace a
			// legitimate record from the retention window.
			info, err := dir.root.Lstat(rec.leaf)
			if err != nil || !info.Mode().IsRegular() || storeLink(info) || !os.SameFile(rec.identity, info) {
				continue
			}
			rows = append(rows, ArchiveItem{Store: key.store, Folder: key.folder, Name: name, Kind: "file", Modified: rec.modified})
		}
	}
	slices.SortFunc(rows, func(x, y ArchiveItem) int {
		return cmp.Or(cmp.Compare(x.Store, y.Store), cmp.Compare(x.Folder, y.Folder), cmp.Compare(x.Name, y.Name))
	})
	return rows
}

// Housekeep uses clock for cadence and the constructor's clock for age.
// Drop refers to the sorted pre-scan inventory. The second result contains
// only successful deletions. A nil h selects this area's own scheduler.
func (a *ArchiveStore) Housekeep(h *Housekeeper, clock time.Time, force bool, freeMB *int64, contacts []string) (HousekeepingResult, []ArchiveItem, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.check(); err != nil {
		return HousekeepingResult{}, nil, err
	}
	if h == nil {
		h = &a.house
	}
	rows := a.entries()
	plan := h.CheckAt(clock, a.now(), force, freeMB, contacts, rows)
	var result error
	var removed []ArchiveItem
	for _, index := range plan.Drop {
		entry := rows[index]
		if err := a.remove(archiveFolder{entry.Store, entry.Folder}, entry.Name); err != nil {
			result = err
			continue
		}
		removed = append(removed, entry)
	}
	return plan, removed, result
}
