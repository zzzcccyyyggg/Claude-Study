package gate

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"wscompute/station"
)

// LocalDownloadState holds checked blocks for one destination. Its zero
// value is memory-only. Do not copy a state after first use. The owner of a
// persistent destination must serialize writes to that name.
type LocalDownloadState struct {
	// stopAfterOne is used only by the offline interruption exercise.
	stopAfterOne bool
	stopped      bool
	mu           sync.Mutex
	writes       sync.Mutex
	path         string
	size         int64
	modified     time.Time
	blocks       [][]byte

	dir  string
	name string
	base os.FileInfo
}

const partSuffix = ".传输中"

var errDownloadStore = errors.New("下载暂存目录或文件无效")

// OpenLocalDownload binds an existing private directory and one filename.
// A new instance reopens the PC client's .传输中 and .传输中.json on the first
// metadata reply. Nothing is published until the transfer's full sum matches.
func OpenLocalDownload(dir, name string) (*LocalDownloadState, error) {
	if dir == "" || !station.ValidSharedName(name) || !filepath.IsLocal(name) ||
		!station.ValidSharedName(name+partSuffix+".json") || strings.HasSuffix(name, partSuffix) || strings.HasSuffix(strings.ToLower(name), partSuffix+".json") {
		return nil, errDownloadStore
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, errDownloadStore
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return nil, errDownloadStore
	}
	s := &LocalDownloadState{dir: dir, name: name, base: st}
	root, err := s.openRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return s, nil
}

// Progress reports the saved blocks after an attempt. A completed
// transfer resets the counters. Incomplete data is never returned.
func (s *LocalDownloadState) Progress() (int, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int
	var size int64
	for _, b := range s.blocks {
		if len(b) > 0 {
			n++
			size += int64(len(b))
		}
	}
	return n, size
}

type downloadRecord struct {
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"mtime"`
	Chunk    int       `json:"chunk"`
	Done     [][2]int  `json:"done"`
}

func (s *LocalDownloadState) openRoot() (*os.Root, error) {
	r, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, errDownloadStore
	}
	here, err := r.Stat(".")
	if err != nil || !os.SameFile(here, s.base) {
		r.Close()
		return nil, errDownloadStore
	}
	for _, path := range []string{s.name, s.name + partSuffix, s.name + partSuffix + ".json"} {
		st, e := r.Lstat(path)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil || !st.Mode().IsRegular() {
			r.Close()
			return nil, errDownloadStore
		}
	}
	return r, nil
}

func (s *LocalDownloadState) resetLocked() {
	s.path = ""
	s.size = 0
	s.modified = time.Time{}
	s.blocks = nil
}

func (s *LocalDownloadState) discardLocked() {
	if s.dir == "" {
		return
	}
	r, e := s.openRoot()
	if e != nil {
		return
	}
	defer r.Close()
	_ = r.Remove(s.name + partSuffix + ".json")
	_ = r.Remove(s.name + partSuffix)
}

func readLocalPart(r *os.Root, name string, limit int64) ([]byte, error) {
	st, err := r.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, errDownloadStore
	}
	f, err := r.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return nil, errDownloadStore
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) != st.Size() {
		return nil, errDownloadStore
	}
	return raw, nil
}

// A malformed sidecar must never mark an unreceived block as complete.
// In particular [0] cannot be decoded as the inclusive range [0,0].
func parseDownloadRecord(raw []byte, rec *downloadRecord, n int) ([]bool, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, false
	}
	fields := map[string]json.RawMessage{}
	for dec.More() {
		key, e := dec.Token()
		k, ok := key.(string)
		if e != nil || !ok || fields[k] != nil {
			return nil, false
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil, false
		}
		fields[k] = value
	}
	if len(fields) != 5 || station.DecodeStrict(raw, rec) != nil {
		return nil, false
	}
	var endpoints [][]*int
	if json.Unmarshal(fields["done"], &endpoints) != nil || len(endpoints) > n || len(endpoints) != len(rec.Done) {
		return nil, false
	}
	for _, pair := range endpoints {
		if len(pair) != 2 || pair[0] == nil || pair[1] == nil {
			return nil, false
		}
	}
	done := make([]bool, n)
	return done, station.ExpandRanges(rec.Done, done) == nil
}

func (s *LocalDownloadState) prepareLocked(path string, size int64, modified time.Time) error {
	if size <= station.InlineBytes || size > LocalAttachmentLimit {
		return errDownloadStore
	}
	if s.dir == "" && !modified.IsZero() && s.path == path && s.size == size && s.modified.Equal(modified) {
		return nil
	}
	s.stopped = false
	s.path, s.size, s.modified = path, size, modified
	s.blocks = make([][]byte, station.FolderBlocks(size))
	if s.dir == "" {
		return nil
	}
	root, err := s.openRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	part := s.name + partSuffix
	raw, err := readLocalPart(root, part+".json", 16<<10)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var rec downloadRecord
	done, ok := parseDownloadRecord(raw, &rec, len(s.blocks))
	if !ok || modified.IsZero() || rec.Path != path || rec.Size != size || !rec.Modified.Equal(modified) || rec.Chunk != station.ChunkSize {
		return nil
	}
	data, err := readLocalPart(root, part, LocalAttachmentLimit)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if int64(len(data)) > size {
		return nil
	}
	for i, present := range done {
		off := i * station.ChunkSize
		end := off + station.FolderChunk(size, i)
		if present && end <= len(data) {
			s.blocks[i] = data[off:end:end]
		}
	}
	return nil
}

// Replace only after writing a private, fully flushed file. Never open a
// pre-existing partial file or a hard-linked destination for writing.
func commitDownloadFile(root *os.Root, name string, write func(*os.File) error) error {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return err
	}
	tmp := ".pc-" + hex.EncodeToString(buf[:]) + ".tmp"
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return root.Rename(tmp, name)
}

func (s *LocalDownloadState) storeBlock(i int, data []byte) error {
	s.writes.Lock()
	defer s.writes.Unlock()
	if s.stopped {
		return ErrLocalStreamsBroken
	}
	if i < 0 || i >= len(s.blocks) || len(data) != station.FolderChunk(s.size, i) {
		return errDownloadStore
	}
	if len(s.blocks[i]) != 0 {
		if bytes.Equal(s.blocks[i], data) {
			return nil
		}
		return errDownloadStore
	}
	if s.dir != "" {
		if err := s.checkpoint(i, data); err != nil {
			return err
		}
	}
	s.blocks[i] = data
	if s.stopAfterOne {
		s.stopped = true
		return ErrLocalStreamsBroken
	}
	return nil
}

// The offline envelope is at most three blocks. Rebuild the sparse part from
// verified blocks and publish the ranges last. If the ranges change identity,
// an old sidecar must never describe a newly replaced file after a crash.
func (s *LocalDownloadState) checkpoint(index int, data []byte) error {
	r, err := s.openRoot()
	if err != nil {
		return err
	}
	defer r.Close()
	part := s.name + partSuffix
	done := make([]bool, len(s.blocks))
	anyBlock := false
	for i, b := range s.blocks {
		done[i] = len(b) != 0
		anyBlock = anyBlock || done[i]
	}
	if !anyBlock {
		if err := r.Remove(part + ".json"); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := commitDownloadFile(r, part, func(f *os.File) error {
		for i, b := range s.blocks {
			if i == index {
				b = data
			}
			if len(b) != 0 {
				if _, e := f.WriteAt(b, int64(i)*station.ChunkSize); e != nil {
					return e
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	done[index] = true
	rec := downloadRecord{Path: s.path, Size: s.size, Modified: s.modified, Chunk: station.ChunkSize, Done: station.DoneRanges(done)}
	return commitDownloadFile(r, part+".json", func(f *os.File) error { return json.NewEncoder(f).Encode(rec) })
}

func (s *LocalDownloadState) finishLocked(data []byte) error {
	if int64(len(data)) != s.size {
		return errDownloadStore
	}
	if s.dir == "" {
		return nil
	}
	r, err := s.openRoot()
	if err != nil {
		return err
	}
	defer r.Close()
	part := s.name + partSuffix
	// Publish the bytes just verified by the client, never the handle of an
	// externally replaceable partial file.
	if err := commitDownloadFile(r, s.name, func(f *os.File) error { _, e := f.Write(data); return e }); err != nil {
		return err
	}
	_ = r.Remove(part + ".json")
	_ = r.Remove(part)
	return nil
}
