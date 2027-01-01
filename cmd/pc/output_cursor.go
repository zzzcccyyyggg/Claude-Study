package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

// A cursor contains only a delivered byte count. The primary installed
// socket keeps the archived client's filename. Other installed sockets
// have separate namespaces, even if two stations issue the same job ID.
type outputCursor struct {
	path    string
	initial os.FileInfo
	offset  int64
}

func outputCursorPath(c *client, id string) string {
	if c == nil || !filepath.IsAbs(c.outputRoot) || !validSafeVMJobID(id) || !validVMConnectSocket(c.route) {
		return ""
	}
	base := filepath.Join(c.outputRoot, "pc", "exec")
	if c.route != defaultGate {
		// Only the installed socket grammar can reach this join.
		base = filepath.Join(base, filepath.FromSlash(c.route[len("/run/"):]))
	}
	return filepath.Join(base, id+".json")
}

// Reject ambiguous, shared or oversized files. A cache failure must not
// prevent reading a job or cause replacement of an untrusted file.
func readOutputOffset(dir *os.Root, leaf string, f *os.File, initial os.FileInfo) (int64, bool) {
	if !privateSyncFile(f, dir, leaf) || !sameInput(f, initial) || initial.Size() > 128 {
		return 0, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, 129))
	if err != nil || int64(len(raw)) != initial.Size() || !sameInput(f, initial) {
		return 0, false
	}
	fields, ok := exactPCFields(raw, "offset")
	var value int64
	if !ok || !toolchainField(fields["offset"], &value) || value < 0 {
		return 0, false
	}
	return value, true
}

func loadOutputCursor(c *client, id string, jsonOut bool) outputCursor {
	// JSON reports are buffered until a verified exit. They always start
	// at zero and never consume a console reader's saved progress.
	if jsonOut {
		return outputCursor{}
	}
	path := outputCursorPath(c, id)
	if path == "" {
		return outputCursor{}
	}
	parent, leaf := filepath.Split(path)
	dir, err := realDir(parent, false)
	if os.IsNotExist(err) {
		return outputCursor{path: path}
	}
	if err != nil {
		return outputCursor{}
	}
	defer dir.Close()
	st, err := dir.Lstat(leaf)
	if os.IsNotExist(err) {
		return outputCursor{path: path}
	}
	if err != nil || !st.Mode().IsRegular() || transferLink(st) {
		return outputCursor{}
	}
	f, err := dir.OpenFile(leaf, os.O_RDONLY|transferNoFollow, 0)
	if err != nil {
		return outputCursor{}
	}
	defer f.Close()
	value, ok := readOutputOffset(dir, leaf, f, st)
	if !ok {
		return outputCursor{}
	}
	return outputCursor{path: path, initial: st, offset: value}
}

// Recheck the initial entry immediately before changing it. In particular,
// a stale reader cannot clear a newer reader's progress. New files use a
// no-replace link and existing files use a same-directory atomic rename.
func (cur outputCursor) finish(offset int64, complete bool) {
	if cur.path == "" || complete && cur.initial == nil || !complete && (offset < cur.offset || cur.initial != nil && offset == cur.offset) {
		return
	}
	parent, leaf := filepath.Split(cur.path)
	dir, err := realDir(parent, cur.initial == nil)
	if err != nil {
		return
	}
	defer dir.Close()
	var tmp string
	if !complete {
		nonce, e := newSyncID()
		if e != nil {
			return
		}
		tmp = ".progress-" + nonce
		f, e := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|transferNoFollow, 0600)
		if e != nil {
			return
		}
		defer dir.Remove(tmp)
		_, e = fmt.Fprintf(f, `{"offset":%d}`, offset)
		valid := e == nil && privateSyncFile(f, dir, tmp)
		if f.Close() != nil || !valid {
			return
		}
		if cur.initial == nil {
			_ = dir.Link(tmp, leaf)
			return
		}
	}
	st, err := dir.Lstat(leaf)
	if err != nil || !st.Mode().IsRegular() || transferLink(st) || !os.SameFile(cur.initial, st) {
		return
	}
	f, err := dir.OpenFile(leaf, os.O_RDONLY|transferNoFollow, 0)
	if err != nil {
		return
	}
	if runtime.GOOS != "windows" {
		defer f.Close()
		if lockPartial(f) != nil {
			return
		}
	}
	value, valid := readOutputOffset(dir, leaf, f, cur.initial)
	if runtime.GOOS == "windows" {
		_ = f.Close()
	}
	if !valid || value != cur.offset {
		return
	}
	if complete {
		_ = dir.Remove(leaf)
	} else {
		_ = dir.Rename(tmp, leaf)
	}
}
