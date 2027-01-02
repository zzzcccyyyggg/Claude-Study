package workspace

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

// All relative names here are constants or already validated workspace IDs.
// Pin every directory before inspecting its children, including the parents
// of the explicit root. Never resolve an absolute path from a state record.
func offlineRoot(name string) (*os.Root, error) {
	volume := filepath.VolumeName(name)
	base := volume + string(filepath.Separator)
	if !filepath.IsAbs(name) || len(volume) > 2 || name == base ||
		filepath.Clean(name) != name || !utf8.ValidString(name) ||
		strings.ContainsRune(name, 0) || strings.HasPrefix(filepath.ToSlash(name), "//") {
		return nil, ErrInvalid
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return offlineDir(root, filepath.ToSlash(strings.TrimPrefix(name, base)), false)
}

func offlineDir(root *os.Root, name string, create bool) (*os.Root, error) {
	current, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	for part := range strings.SplitSeq(name, "/") {
		if !filepath.IsLocal(part) || part == "." || part == ".." || strings.ContainsAny(part, "\\:") {
			current.Close()
			return nil, ErrInvalid
		}
		info, err := current.Lstat(part)
		if errors.Is(err, os.ErrNotExist) && create {
			if err = current.Mkdir(part, 0700); err == nil {
				info, err = current.Lstat(part)
			}
		}
		if err != nil {
			current.Close()
			return nil, err
		}
		if !info.IsDir() || bridgeHomeLink(info) {
			current.Close()
			return nil, ErrInvalid
		}
		next, err := current.OpenRoot(part)
		current.Close()
		if err != nil {
			return nil, err
		}
		opened, err := next.Stat(".")
		if err != nil || bridgeHomeLink(opened) || !os.SameFile(info, opened) {
			next.Close()
			return nil, ErrInvalid
		}
		current = next
	}
	return current, nil
}

// Nil data means absence. A present empty flag is a non-nil zero-length
// slice. Retain the original permissions to restore changed resource units.
type offlineFile struct {
	data []byte
	mode os.FileMode
}

func offlineRead(dir *os.Root, name string, limit int) (offlineFile, error) {
	return offlineBoundedRead(dir, name, limit, false)
}

// The default read requires a complete file. Only the three optional cgroup
// samples use a bounded prefix, like the original Files.read_text(limit=...).
func offlineBoundedRead(dir *os.Root, name string, limit int, prefix bool) (offlineFile, error) {
	return offlineOwnedRead(dir, name, limit, prefix, nil)
}

// Check ownership against the opened file before reading any bytes. An agent
// observation is tied to the owner of its synthetic home, never to an account
// resolved on the machine running workspace-ctl.
func offlineOwnedRead(dir *os.Root, name string, limit int, prefix bool, owner func(os.FileInfo) bool) (offlineFile, error) {
	info, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return offlineFile{}, nil
	}
	if err != nil || !info.Mode().IsRegular() || bridgeHomeLink(info) || !prefix && info.Size() > int64(limit) {
		return offlineFile{}, ErrManagedIO
	}
	file, err := dir.OpenFile(name, offlineReadFlags, 0)
	if err != nil {
		return offlineFile{}, ErrManagedIO
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || bridgeHomeLink(opened) ||
		!os.SameFile(info, opened) || !offlineSingleLink(file, opened) || owner != nil && !owner(opened) {
		return offlineFile{}, ErrManagedIO
	}
	bound := int64(limit)
	if !prefix {
		bound++
	}
	data, err := io.ReadAll(io.LimitReader(file, bound))
	if err != nil || len(data) > limit {
		return offlineFile{}, ErrManagedIO
	}
	return offlineFile{data: data, mode: opened.Mode().Perm()}, nil
}

func offlineOptional(root *os.Root, path, name string, limit int) ([]byte, error) {
	dir, err := offlineDir(root, path, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	file, err := offlineRead(dir, name, limit)
	return file.data, err
}

// The directory lock serializes cooperating writers. Check for external
// changes just before publishing or rolling back a file. Never open the
// destination for truncation.
func offlineReplace(dir *os.Root, name string, before offlineFile, data []byte) error {
	unchanged := func() bool {
		current, err := offlineRead(dir, name, len(before.data))
		return err == nil && current.mode == before.mode && (current.data == nil) == (before.data == nil) &&
			bytes.Equal(current.data, before.data)
	}
	if data == nil || before.data != nil && bytes.Equal(before.data, data) {
		if !unchanged() {
			return ErrHomeConflict
		}
		if data == nil && before.data != nil {
			return dir.Remove(name)
		}
		return nil
	}
	tmp := ".workspace-ctl-" + rand.Text()
	file, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = file.Write(data); err == nil && before.data != nil {
		err = file.Chmod(before.mode)
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil && !unchanged() {
		err = ErrHomeConflict
	}
	if err == nil {
		err = dir.Rename(tmp, name)
	}
	if err != nil {
		dir.Remove(tmp)
	}
	return err
}

func offlineWrite(dir *os.Root, name string, limit int, data []byte) error {
	before, err := offlineRead(dir, name, limit)
	if err != nil {
		return err
	}
	return offlineReplace(dir, name, before, data)
}

// offlineRegularSample tests a constant or validated basename under a
// pinned directory. Missing and non-regular entries are negative observations.
// Return unknown for shared files or access errors. Never read file contents.
func offlineRegularSample(dir *os.Root, name string) *bool {
	info, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return new(bool)
	}
	if err != nil {
		return nil
	}
	if !info.Mode().IsRegular() || bridgeHomeLink(info) {
		return new(bool)
	}
	var file *os.File
	if runtime.GOOS == "windows" {
		// On Unix Lstat already includes the link count. Windows needs
		// a handle to the same file. Only its metadata is consulted.
		file, err = dir.OpenFile(name, offlineReadFlags, 0)
		if err != nil {
			return nil
		}
		defer file.Close()
		opened, err := file.Stat()
		if err != nil || !opened.Mode().IsRegular() || bridgeHomeLink(opened) || !os.SameFile(info, opened) {
			return nil
		}
	}
	if !offlineSingleLink(file, info) {
		return nil
	}
	present := true
	return &present
}
