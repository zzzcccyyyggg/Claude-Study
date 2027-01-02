package vmagent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"
	"wscompute/station"
)

// Hints are local to the explicitly opened desktop, separate from both
// published files and recoverable upload pairs. None is proof of content.
const (
	folderHashFile  = ".pc/offline-hashes.json"
	folderHashLimit = 5000
	folderHashBytes = 16 << 20
	folderCopyLimit = 1 << 30
	folderCopyTime  = 8 * time.Second
)

type folderHash struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Modified int64  `json:"mtime_ns"`
	SHA      string `json:"sha256"`
	Seen     int64  `json:"seen_ns"`
	// A completed download may help another operation in this process.
	// Reading a file does not publish a new persistent record.
	transient bool
}

type folderHashIndex struct {
	Version int                   `json:"v"`
	Files   map[string]folderHash `json:"files"`
}

func copySize(n int64) bool {
	return n > station.InlineBytes && n <= folderCopyLimit
}

func validHashPath(rel string) bool {
	clean, e := station.CleanRel(rel)
	return e == nil && clean == rel && !station.Protected(clean)
}

// loadHashes and saveHashes run synchronously on the FileArea lane. A
// missing or unusable index is a cold start, even in a pre-existing root.
func (f *FolderService) loadHashes() {
	if f.known != nil {
		return
	}
	f.known = make(map[string]folderHash)
	dir, leaf, err := copyParent(f.store.root, folderHashFile, false)
	if err != nil {
		return
	}
	defer dir.Close()
	st, err := dir.Lstat(leaf)
	if err != nil || !st.Mode().IsRegular() || !toolFileOwner(st) || st.Size() <= 0 || st.Size() > folderHashBytes {
		return
	}
	in, err := dir.OpenFile(leaf, toolReadFlags, 0)
	if err != nil {
		return
	}
	defer in.Close()
	current, err := in.Stat()
	if err != nil || !unchanged(st, current) || !toolFileHandleOK(in) || !toolFileOwner(current) {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(in, st.Size()+1))
	var index folderHashIndex
	if err != nil || int64(len(raw)) != st.Size() || station.DecodeStrict(raw, &index) != nil ||
		index.Version != 1 || len(index.Files) > folderHashLimit {
		return
	}
	for key, h := range index.Files {
		if key == strings.ToLower(h.Path) && validHashPath(h.Path) && validHash(h.SHA) && copySize(h.Size) {
			f.known[key] = h
		}
	}
}

func (f *FolderService) saveHashes() {
	dir, leaf, err := copyParent(f.store.root, folderHashFile, false)
	if err != nil {
		return
	}
	defer dir.Close()
	before, err := dir.Lstat(leaf)
	if err == nil {
		if !before.Mode().IsRegular() || !toolFileOwner(before) || before.Mode().Perm()&0200 == 0 {
			return
		}
	} else if !os.IsNotExist(err) {
		return
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	files := make(map[string]folderHash, len(f.known))
	for k, h := range f.known {
		if !h.transient {
			files[k] = h
		}
	}
	if enc.Encode(folderHashIndex{Version: 1, Files: files}) != nil || buf.Len() > folderHashBytes {
		return
	}
	tmp, err := stageCopy(context.Background(), dir, &buf, int64(buf.Len()))
	if err != nil {
		return
	}
	defer dir.Remove(tmp)
	// A late write error cannot turn an already published file into a
	// failed upload. Leave the old, separately verifiable hints in place.
	if before == nil {
		_ = dir.Link(tmp, leaf)
	} else if st, e := dir.Lstat(leaf); e == nil && unchanged(before, st) {
		_ = dir.Rename(tmp, leaf)
	}
}

func (f *FolderService) rememberHash(rel string, size int64, digest string, persist bool) {
	f.loadHashes()
	key := strings.ToLower(rel)
	// Inline files are always sent in the registration itself. Retain
	// only sizes that can actually be copied without a data connection.
	if !copySize(size) || !validHashPath(rel) || f.AllowReuse != nil && !f.AllowReuse(rel, rel) {
		if _, found := f.known[key]; persist && found {
			delete(f.known, key)
			f.saveHashes()
		}
		return
	}
	dir, leaf, err := f.parent(rel, false)
	if err != nil {
		return
	}
	defer dir.Close()
	st, err := dir.Lstat(leaf)
	if err != nil || !st.Mode().IsRegular() || st.Size() != size {
		return
	}
	h := folderHash{Path: rel, Size: size, Modified: st.ModTime().UnixNano(), SHA: digest, Seen: f.now().UnixNano(), transient: !persist}
	if old, ok := f.known[key]; !persist && ok && old.Path == rel && old.Size == size && old.Modified == h.Modified && old.SHA == digest {
		return
	}
	f.known[key] = h
	if len(f.known) > folderHashLimit {
		oldest := key
		for k, entry := range f.known {
			if n := f.known[oldest].Seen; entry.Seen < n || entry.Seen == n && k < oldest {
				oldest = k
			}
		}
		delete(f.known, oldest)
	}
	if persist {
		f.saveHashes()
	}
}

// Apply only completed directory/file mutations. Do not scan the desktop
// for other sources or infer a file's content from its name.
func (f *FolderService) relocateHashes(from, to string) {
	f.loadHashes()
	changed := false
	moved := make(map[string]folderHash)
	for key, h := range f.known {
		if h.Path != from && !strings.HasPrefix(h.Path, from+"/") {
			continue
		}
		delete(f.known, key)
		changed = true
		if to != "" {
			dst := to + strings.TrimPrefix(h.Path, from)
			if validHashPath(dst) && (f.AllowReuse == nil || f.AllowReuse(h.Path, dst)) {
				h.Path = dst
				moved[strings.ToLower(dst)] = h
			}
		}
	}
	if changed {
		for k, h := range moved {
			f.known[k] = h
		}
		f.saveHashes()
	}
}
