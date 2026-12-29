package wxbridge

import (
	"crypto/sha256"
	"io"
	"os"
	"strconv"
	"time"
)

// NewArchiveStore creates a fresh temporary root. It never reopens existing
// directories or consults a client's account, profile or configuration.
func NewArchiveStore(now func() time.Time) (*ArchiveStore, error) {
	if now == nil {
		now = time.Now
	}
	path, err := os.MkdirTemp("", "wscompute-archives-")
	if err != nil {
		return nil, ErrStoreUnsafe
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		_ = os.Remove(path)
		return nil, ErrStoreUnsafe
	}
	identity, err := root.Stat(".")
	if err != nil || !privateArchiveDir(root, identity) {
		root.Close()
		_ = os.Remove(path)
		return nil, ErrStoreUnsafe
	}
	a := &ArchiveStore{now: now, root: root, identity: identity, folders: make(map[archiveFolder]*archiveDir)}
	if err = a.check(); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

func privateArchiveDir(root *os.Root, identity os.FileInfo) bool {
	dir, err := root.Open(".")
	if err != nil {
		return false
	}
	defer dir.Close()
	info, err := dir.Stat()
	return err == nil && info.IsDir() && !storeLink(info) && os.SameFile(identity, info) && storePrivateDir(dir, false) == nil
}

func (a *ArchiveStore) check() error {
	if a.root == nil {
		return os.ErrClosed
	}
	info, err := os.Lstat(a.root.Name())
	if err != nil || storeLink(info) || !info.IsDir() || !os.SameFile(a.identity, info) || !privateArchiveDir(a.root, a.identity) {
		return ErrStoreUnsafe
	}
	return nil
}

// Directory and leaf numbers never depend on a message or contact name.
func (a *ArchiveStore) next(prefix string) string {
	a.serial++
	return prefix + "-" + strconv.FormatUint(a.serial, 16)
}

func (a *ArchiveStore) folder(key archiveFolder, create bool) (*archiveDir, error) {
	if d := a.folders[key]; d != nil {
		if !d.attached(a.root) {
			return nil, ErrStoreUnsafe
		}
		return d, nil
	}
	if !create {
		return nil, os.ErrNotExist
	}
	leaf := a.next("scope")
	if a.root.Mkdir(leaf, 0700) != nil {
		return nil, ErrStoreUnsafe
	}
	root, err := stepStoreDir(a.root, leaf)
	if err != nil {
		return nil, ErrStoreUnsafe
	}
	info, err := root.Stat(".")
	d := &archiveDir{root: root, identity: info, leaf: leaf, files: make(map[string]archiveFile)}
	if err != nil || !d.attached(a.root) {
		root.Close()
		return nil, ErrStoreUnsafe
	}
	a.folders[key] = d
	return d, nil
}

func (d *archiveDir) attached(parent *os.Root) bool {
	info, err := parent.Lstat(d.leaf)
	return err == nil && info.IsDir() && !storeLink(info) && os.SameFile(d.identity, info) && privateArchiveDir(d.root, d.identity)
}

// The original plain-text and binary archives use create-exclusive writes.
// A record is indexed only after the exact created file has been synced.
func (d *archiveDir) create(leaf string, raw []byte) (archiveFile, error) {
	f, err := d.root.OpenFile(leaf, os.O_WRONLY|os.O_CREATE|os.O_EXCL|storeOpenFlags, 0600)
	if err != nil {
		return archiveFile{}, ErrStoreUnsafe
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !storePrivateFile(f, info) {
		f.Close()
		return archiveFile{}, ErrStoreUnsafe
	}
	sum := sha256.Sum256(raw)
	n, err := f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	closed := f.Close()
	current, statErr := d.root.Lstat(leaf)
	if statErr != nil || !current.Mode().IsRegular() || storeLink(current) || !os.SameFile(info, current) {
		return archiveFile{}, ErrStoreUnsafe
	}
	if err != nil || closed != nil || n != len(raw) || current.Size() != int64(n) {
		d.root.Remove(leaf)
		return archiveFile{}, ErrStoreUnsafe
	}
	return archiveFile{leaf: leaf, identity: current, digest: sum}, nil
}

// regular also excludes hard links, reparse points and non-private files.
func (d *archiveDir) open(rec archiveFile) (*os.File, error) {
	store := Store{root: d.root}
	f, err := store.regular(rec.leaf, os.O_RDONLY)
	if err != nil {
		return nil, ErrStoreUnsafe
	}
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, rec.identity) {
		f.Close()
		return nil, ErrStoreUnsafe
	}
	return f, nil
}

func (d *archiveDir) read(rec archiveFile) ([]byte, error) {
	f, err := d.open(rec)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	size := rec.identity.Size()
	data := make([]byte, size+1)
	n, err := io.ReadFull(f, data)
	if int64(n) != size || (err != io.EOF && err != io.ErrUnexpectedEOF) || sha256.Sum256(data[:n]) != rec.digest {
		return nil, ErrStoreUnsafe
	}
	return data[:n:n], nil
}

func (d *archiveDir) remove(name string) error {
	rec := d.files[name]
	if _, err := d.root.Lstat(rec.leaf); os.IsNotExist(err) {
		delete(d.files, name)
		return nil
	}
	f, err := d.open(rec)
	if err != nil {
		return err
	}
	f.Close()
	if d.root.Remove(rec.leaf) != nil {
		return ErrStoreUnsafe
	}
	delete(d.files, name)
	return nil
}

// Purge through the original pinned handles, then unlink only verified
// empty directories. No recursive path removal, even on cleanup errors.
func (a *ArchiveStore) retire(store string) error {
	var result error
	for key, dir := range a.folders {
		if store != "" && key.store != store {
			continue
		}
		delete(a.folders, key)
		for name := range dir.files {
			if dir.remove(name) != nil {
				result = ErrStoreUnsafe
			}
		}
		same := dir.attached(a.root)
		err := dir.root.Close()
		if err != nil || !same || a.root.Remove(dir.leaf) != nil {
			result = ErrStoreUnsafe
		}
	}
	return result
}

func (a *ArchiveStore) Close() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.root == nil {
		return a.closeErr
	}
	a.closeErr = a.retire("")
	path := a.root.Name()
	same := a.check() == nil
	if a.root.Close() != nil || !same || os.Remove(path) != nil {
		a.closeErr = ErrStoreUnsafe
	}
	a.root = nil
	return a.closeErr
}
