package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"wscompute/vmproto"
)

const maxSyncCache = 128 << 20

// The archived cache is independent of the station. The same basename
// can map to a different source tree, so require the full root as well.
type syncScanCache struct {
	Root  string                     `json:"root"`
	Files map[string]json.RawMessage `json:"files"`
}

func (s syncStorage) scanPath(project string) string {
	// Only the Linux stamp contains all seven original values. In
	// particular a file's creation time cannot stand in for ctime.
	if runtime.GOOS != "linux" || !filepath.IsAbs(s.root) || !vmproto.ValidSyncProject(project) {
		return ""
	}
	return filepath.Join(s.root, "pc", "sync", project+".json")
}

func loadSyncScan(path, root string) map[string]json.RawMessage {
	if path == "" {
		return nil
	}
	dir, err := realDir(filepath.Dir(path), false)
	if err != nil {
		return nil
	}
	defer dir.Close()
	name := filepath.Base(path)
	st, err := dir.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || transferLink(st) || st.Size() > maxSyncCache {
		return nil
	}
	f, err := dir.OpenFile(name, os.O_RDONLY|transferNoFollow, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	if !privateSyncFile(f, dir, name) || !sameInput(f, st) {
		return nil
	}
	var result syncScanCache
	dec := json.NewDecoder(io.LimitReader(f, maxSyncCache+1))
	if dec.Decode(&result) != nil || dec.Decode(new(any)) != io.EOF || !sameInput(f, st) ||
		result.Root != root || len(result.Files) > vmproto.MaxSyncEntries {
		return nil
	}
	return result.Files
}

// Never edit an existing cache in place. Malformed, unwritable or missing
// digest caches are misses, not reasons to trust or reject project data.
func saveSyncScan(path, root string, files []syncBlob) {
	if path == "" {
		return
	}
	dir, err := realDir(filepath.Dir(path), true)
	if err != nil {
		return
	}
	defer dir.Close()
	name := filepath.Base(path)
	if st, e := dir.Lstat(name); !os.IsNotExist(e) && (e != nil || !st.Mode().IsRegular() || transferLink(st)) {
		return
	}
	cache := syncScanCache{Root: root, Files: make(map[string]json.RawMessage, len(files))}
	for _, b := range files {
		rel, err := filepath.Rel(root, b.path)
		if err != nil || !filepath.IsLocal(rel) {
			return
		}
		entry, err := json.Marshal([]any{b.scanStamp(), b.hash})
		if err != nil {
			return
		}
		cache.Files[filepath.ToSlash(rel)] = entry
	}
	suffix, err := newSyncID()
	if err != nil {
		return
	}
	tmp := ".scan-" + suffix
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|transferNoFollow, 0600)
	if err != nil {
		return
	}
	defer dir.Remove(tmp)
	err = json.NewEncoder(f).Encode(cache)
	st, statErr := f.Stat()
	if closeErr := f.Close(); err != nil || closeErr != nil || statErr != nil || st.Size() > maxSyncCache {
		return
	}
	_ = dir.Rename(tmp, name)
}

func (b syncBlob) scanStamp() []any {
	m := b.meta
	return []any{m.key.device, m.key.inode, m.changeSec*1e9 + m.changeNS, b.info.ModTime().UnixNano(), b.size, m.mode, m.links}
}

func (b syncBlob) cachedHash(f *os.File, raw []byte) string {
	if len(raw) == 0 || runtime.GOOS != "linux" {
		return ""
	}
	var record []json.RawMessage
	var hash string
	if json.Unmarshal(raw, &record) != nil || len(record) != 2 || json.Unmarshal(record[1], &hash) != nil || !syncDigest(hash) {
		return ""
	}
	stamp, err := json.Marshal(b.scanStamp())
	var saved bytes.Buffer
	if err != nil || json.Compact(&saved, record[0]) != nil || !bytes.Equal(saved.Bytes(), stamp) {
		return ""
	}
	// A cache hit must never skip the PEM inspection. Re-scan the whole
	// file whenever a potential header is present.
	prefix := make([]byte, min(int64(1024), b.size))
	if n, e := f.ReadAt(prefix, 0); e != nil || n != len(prefix) || b.check(f) != nil {
		return ""
	}
	var guard syncPEMCheck
	if guard.check(prefix, true) != nil || guard.pem {
		return ""
	}
	return hash
}
