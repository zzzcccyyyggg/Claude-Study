package vmagent

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

var errCopyMiss = errors.New("station copy source no longer available")

// The copy budget covers all candidate reads, not just the directory
// lookup. It does not extend the parent operation or apply to normal put.
type folderCopyReader struct {
	in       *os.File
	now      func() time.Time
	deadline time.Time
}

func (r folderCopyReader) Read(p []byte) (int, error) {
	if r.now().After(r.deadline) {
		return 0, errCopyMiss
	}
	n, err := r.in.Read(p)
	if err != nil && err != io.EOF {
		return n, errCopyMiss
	}
	return n, err
}

func (f *FolderService) copySame(ctx context.Context, x *folderTransfer, digest string) (string, error) {
	if !copySize(x.size) {
		return "", nil
	}
	deadline := f.now().Add(folderCopyTime)
	f.loadHashes()
	target := strings.ToLower(x.path)
	var names []string
	for key, h := range f.known {
		if key != target && h.Size == x.size && h.SHA == digest &&
			(f.AllowReuse == nil || f.AllowReuse(h.Path, x.path)) {
			names = append(names, h.Path)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		if f.now().After(deadline) {
			break
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		key := strings.ToLower(name)
		err := f.copyCandidate(ctx, x, f.known[key], deadline)
		if err == nil {
			// No xfer token was granted. Only this destination's old
			// private partial is now redundant.
			f.dropCopiedPartial(x.path)
			return name, nil
		}
		if err != errCopyMiss && err != errFolderChecksum {
			return "", err
		}
		if !f.now().After(deadline) {
			delete(f.known, key)
		}
	}
	return "", ctx.Err()
}

func (f *FolderService) copyCandidate(ctx context.Context, x *folderTransfer, h folderHash, deadline time.Time) error {
	in, before, err := f.source(h.Path)
	if err != nil {
		return errCopyMiss
	}
	defer func() {
		if in != nil {
			in.Close()
		}
	}()
	if before.Size() != h.Size || before.ModTime().UnixNano() != h.Modified {
		return errCopyMiss
	}
	// The staging pass in install recomputes the entire digest. Recheck
	// both the open file and its name directly before publication.
	verify := func() error {
		if f.now().After(deadline) {
			return errCopyMiss
		}
		after, err := in.Stat()
		if err != nil || !unchanged(before, after) {
			return errCopyMiss
		}
		// A pending removal may not take effect until the last Windows
		// reader has released its handle. Check the name after closing.
		err = in.Close()
		in = nil
		if err != nil {
			return errCopyMiss
		}
		dir, leaf, err := f.parent(h.Path, false)
		if err != nil {
			return errCopyMiss
		}
		defer dir.Close()
		current, err := dir.Lstat(leaf)
		if err != nil || !unchanged(before, current) || f.now().After(deadline) {
			return errCopyMiss
		}
		return nil
	}
	r := folderCopyReader{in: in, now: f.now, deadline: deadline}
	err = f.install(ctx, x, io.LimitReader(r, h.Size), h.SHA, verify)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return errCopyMiss
	}
	return err
}

func (f *FolderService) dropCopiedPartial(rel string) {
	key := folderPartKey(rel)
	for _, ext := range []string{".part", ".json"} {
		name := key + ext
		if st, e := f.parts.Lstat(name); e == nil && st.Mode().IsRegular() && toolFileOwner(st) {
			_ = f.parts.Remove(name)
		}
	}
}
