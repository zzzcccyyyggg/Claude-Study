package vmagent

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
)

const maxToolFile = 1 << 20

type toolFileMerge func([]byte) ([]byte, bool, error)

// The two low bits indicate failures. The next two indicate that a
// conflicting entry was replaced. Adding a missing setting is not a conflict.
func configureToolFiles(home *os.Root) int {
	if home == nil {
		return 3
	}
	result := 0
	for i, c := range [...]struct {
		path  string
		merge toolFileMerge
	}{
		{ToolProxyMavenRelativePath, mergeMaven},
		{ToolProxyGradleRelativePath, mergeGradle},
	} {
		replaced, err := updateToolFile(home, c.path, c.merge)
		if err != nil {
			result |= 1 << i
		} else if replaced {
			result |= 4 << i
		}
	}
	return result
}

func sameToolFile(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && fileVersion(a) == fileVersion(b)
}

func readToolFile(parent *os.Root, name string) ([]byte, os.FileInfo, error) {
	info, err := parent.Lstat(name)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0200 == 0 || info.Size() > maxToolFile || !toolFileOwner(info) {
		return nil, nil, os.ErrPermission
	}
	f, err := parent.OpenFile(name, toolReadFlags, 0)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !sameToolFile(info, opened) || !toolFileHandleOK(f) {
		return nil, nil, os.ErrPermission
	}
	data, err := io.ReadAll(io.LimitReader(f, maxToolFile+1))
	if err != nil {
		return nil, nil, err
	}
	after, err := f.Stat()
	if err != nil || !sameToolFile(info, after) || int64(len(data)) != info.Size() {
		return nil, nil, errors.New("tool configuration changed during read")
	}
	// A non-nil zero-length slice represents an existing empty file.
	return data, info, nil
}

func updateToolFile(home *os.Root, rel string, merge toolFileMerge) (bool, error) {
	parent, name, err := copyParent(home, rel, true)
	if err != nil {
		return false, err
	}
	defer parent.Close()
	source, original, err := readToolFile(parent, name)
	if err != nil {
		return false, err
	}
	next, replaced, err := merge(source)
	if err != nil {
		return false, err
	}
	if bytes.Equal(next, source) {
		return replaced, nil
	}
	if len(next) > maxToolFile {
		return false, errors.New("tool configuration exceeds size limit")
	}
	tmp, err := stageToolFile(parent, next)
	if err != nil {
		return false, err
	}
	if original == nil {
		// A simultaneous creator owns its file. Link publishes the completely
		// written inode only when the destination is still absent.
		err = parent.Link(tmp, name)
		cleanup := parent.Remove(tmp)
		if err == nil {
			err = cleanup
		}
	} else {
		current, check := parent.Lstat(name)
		if check != nil || !sameToolFile(original, current) {
			err = errors.New("tool configuration replaced before publish")
		} else {
			err = parent.Rename(tmp, name)
		}
		if err != nil {
			_ = parent.Remove(tmp)
		}
	}
	return replaced && err == nil, err
}

// Create and flush a private sibling before publishing it. The caller owns
// the temporary name on success and must rename or remove it.
func stageToolFile(parent *os.Root, data []byte) (string, error) {
	var token [12]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	tmp := ".wscompute-" + hex.EncodeToString(token[:])
	f, err := parent.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		_ = parent.Remove(tmp)
		return "", err
	}
	return tmp, nil
}
