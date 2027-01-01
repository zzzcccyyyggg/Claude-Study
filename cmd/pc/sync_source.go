package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"wscompute/vmproto"
)

var errSyncChanged = errors.New("项目文件在同步时改变")

type syncFileKey struct{ device, inode uint64 }

type syncMetadata struct {
	key                 syncFileKey
	links               uint64
	mode                uint32
	changeSec, changeNS int64
}

type syncBlob struct {
	path     string
	size     int64
	hash     string
	info     os.FileInfo
	meta     syncMetadata
	cacheHit bool
}

func sameSyncEntry(a, b os.FileInfo) bool {
	return a != nil && b != nil && a.Mode().IsRegular() && a.Mode() == b.Mode() &&
		a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && !transferLink(b) && os.SameFile(a, b)
}

// Match both the open handle and the directory entry. A renamed source can
// otherwise keep delivering the old inode after replacement of its path.
func (b syncBlob) check(f *os.File) error {
	fresh, err := f.Stat()
	if err != nil || !sameSyncEntry(b.info, fresh) {
		return errSyncChanged
	}
	meta, err := syncMetadataOf(f, fresh)
	if err != nil || meta != b.meta {
		return errSyncChanged
	}
	named, err := os.Lstat(b.path)
	if err != nil || !sameSyncEntry(b.info, named) {
		return errSyncChanged
	}
	return nil
}

func (b syncBlob) reopen() (*os.File, error) {
	f, _, err := openSharedInput(b.path)
	if err != nil {
		return nil, err
	}
	if err = b.check(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// The original scans only PEM-like inputs, preserving ten bytes between
// reads so a key header split across blocks is not overlooked.
type syncPEMCheck struct {
	pem  bool
	tail []byte
}

func (p *syncPEMCheck) check(raw []byte, first bool) error {
	if first {
		p.pem = bytes.HasPrefix(bytes.TrimLeft(raw[:min(1024, len(raw))], "\ufeff \t\r\n"), []byte("-----BEGIN"))
	}
	if !p.pem {
		return nil
	}
	needle := []byte("PRIVATE KEY")
	overlap := min(len(needle)-1, len(raw))
	if bytes.Contains(raw, needle) || bytes.Contains(append(p.tail, raw[:overlap]...), needle) {
		return errors.New("检测到私钥，已停止同步")
	}
	p.tail = append(p.tail[:0], raw[len(raw)-overlap:]...)
	return nil
}

// The same pass binds the whole-file digest and any requested block table.
// ReadAt keeps the descriptor offset out of both rehashing and parallel I/O.
// Only callers asking for one inline file keep its bytes.
func (b syncBlob) digest(f *os.File, chunk int, keepBlocks, keepData bool) (string, [][sha256.Size]byte, []byte, error) {
	if chunk <= 0 || b.size < 0 || b.size > vmproto.MaxSyncFile || keepData && b.size > vmproto.MaxSyncInline {
		return "", nil, nil, errSyncChanged
	}
	if err := b.check(f); err != nil {
		return "", nil, nil, err
	}
	sum := sha256.New()
	buf := make([]byte, min(int64(chunk), b.size))
	var blocks [][sha256.Size]byte
	var data []byte
	var guard syncPEMCheck
	for off := int64(0); off < b.size; {
		raw := buf[:min(int64(len(buf)), b.size-off)]
		if n, err := f.ReadAt(raw, off); err != nil || n != len(raw) {
			return "", nil, nil, errSyncChanged
		}
		if err := guard.check(raw, off == 0); err != nil {
			return "", nil, nil, err
		}
		_, _ = sum.Write(raw)
		if keepBlocks {
			blocks = append(blocks, sha256.Sum256(raw))
		}
		if keepData {
			data = append(data, raw...)
		}
		off += int64(len(raw))
	}
	digest := hex.EncodeToString(sum.Sum(nil))
	if b.hash != "" && digest != b.hash || b.check(f) != nil {
		return "", nil, nil, errSyncChanged
	}
	return digest, blocks, data, nil
}

func scanSyncFile(path string, info os.FileInfo, inline bool) (syncBlob, []byte, error) {
	return scanSyncCached(path, info, inline, nil)
}

func scanSyncCached(path string, info os.FileInfo, inline bool, cached []byte) (syncBlob, []byte, error) {
	f, initial, err := openSharedInput(path)
	if err != nil {
		return syncBlob{}, nil, err
	}
	defer f.Close()
	if !sameSyncEntry(info, initial) {
		return syncBlob{}, nil, errSyncChanged
	}
	stamp, err := f.Stat()
	if err != nil || !sameSyncEntry(initial, stamp) {
		return syncBlob{}, nil, errSyncChanged
	}
	meta, err := syncMetadataOf(f, stamp)
	if err != nil {
		return syncBlob{}, nil, err
	}
	b := syncBlob{path: path, size: stamp.Size(), info: stamp, meta: meta}
	if !inline {
		if digest := b.cachedHash(f, cached); digest != "" {
			b.hash, b.cacheHit = digest, true
			return b, nil, nil
		}
	}
	hash, _, data, err := b.digest(f, 1<<20, false, inline && b.size <= vmproto.MaxSyncInline)
	b.hash = hash
	return b, data, err
}

func hashSyncFile(path string, size int64) ([]byte, string, error) {
	st, err := os.Lstat(path)
	if err != nil || st.Size() != size {
		return nil, "", errSyncChanged
	}
	blob, data, err := scanSyncFile(path, st, true)
	return data, blob.hash, err
}

func syncRootAllowed(root string) bool {
	if !vmproto.ValidSyncProject(filepath.Base(root)) {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(root), "/") {
		if syncPrivatePart(part) {
			return false
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		if rel, err := filepath.Rel(root, home); err == nil && filepath.IsLocal(rel) {
			return false
		}
	}
	return true
}

func verifySyncSources(files []syncBlob) error {
	for _, b := range files {
		f, err := b.reopen()
		if err != nil {
			return err
		}
		_, _, _, err = b.digest(f, 1<<20, false, false)
		_ = f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func readSyncIgnore(path string) ([]byte, error) {
	f, st, err := openSharedInput(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = 256 << 10
	if st.Size() > limit {
		return nil, errors.New(".pcignore 超过 256 KiB，已停止同步")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != st.Size() || !sameInput(f, st) {
		return nil, errSyncChanged
	}
	return data, nil
}

type syncIgnoreRule struct {
	pattern                    *regexp.Regexp
	anchored, dirOnly, include bool
}

func syncIgnoreRules(root string) ([]syncIgnoreRule, error) {
	raw, err := readSyncIgnore(filepath.Join(root, ".pcignore"))
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(raw) {
		return nil, errors.New(".pcignore 需要 UTF-8 编码")
	}
	var rules []syncIgnoreRule
	replacer := strings.NewReplacer("\\*\\*/", "(?:.*/)?", "\\*\\*", ".*", "\\*", "[^/]*", "\\?", "[^/]")
	for _, line := range strings.Split(strings.TrimPrefix(string(raw), "\ufeff"), "\n") {
		line = strings.TrimRightFunc(line, unicode.IsSpace)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var rule syncIgnoreRule
		line, rule.include = strings.CutPrefix(line, "!")
		if strings.HasPrefix(line, "\\!") || strings.HasPrefix(line, "\\#") {
			line = line[1:]
		}
		rule.dirOnly = strings.HasSuffix(line, "/")
		line = strings.TrimRight(line, "/")
		rule.anchored = strings.Contains(line, "/")
		line = strings.TrimLeft(line, "/")
		if line == "" || strings.ContainsAny(line, "[]\\") {
			return nil, errors.New(".pcignore 规则暂不支持，已停止同步")
		}
		rule.pattern, err = regexp.Compile("^" + replacer.Replace(regexp.QuoteMeta(line)) + "$")
		if err != nil {
			return nil, errors.New(".pcignore 规则无效")
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

func syncIncluded(rel, name string, dir, withGit bool, rules []syncIgnoreRule) bool {
	if syncPrivatePart(name) || !withGit && strings.EqualFold(name, ".git") {
		return false
	}
	if dir {
		switch name {
		case "node_modules", "target", "build", "dist", ".gradle", ".venv", "venv", "__pycache__", ".next", ".cache":
			return false
		}
	}
	keep := true
	for _, rule := range rules {
		subject := name
		if rule.anchored {
			subject = rel
		}
		if (!rule.dirOnly || dir) && rule.pattern.MatchString(subject) {
			keep = rule.include
		}
	}
	return keep
}
