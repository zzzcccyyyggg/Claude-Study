//go:build !linux

package workspace

import (
	"os"
	"path/filepath"
)

// Non-Linux fixtures have no Linux home UID to compare. Check the name
// and the opened object's identity at each step, including on Windows.
func openBridgeHome(base string, dirs []string, user string) (*os.File, error) {
	dir, err := os.OpenRoot(base)
	if err != nil {
		return nil, bridgeHomeOpenError(err)
	}
	defer func() { dir.Close() }()
	for _, name := range append(dirs, user, ".wxbridge") {
		if !filepath.IsLocal(name) {
			return nil, ErrInvalid
		}
		before, err := dir.Lstat(name)
		if err != nil {
			return nil, bridgeHomeOpenError(err)
		}
		if !before.IsDir() || bridgeHomeLink(before) {
			return nil, ErrHomeUnreadable
		}
		next, err := dir.OpenRoot(name)
		if err != nil {
			return nil, bridgeHomeOpenError(err)
		}
		dir.Close()
		dir = next
		opened, err := dir.Stat(".")
		if err != nil || bridgeHomeLink(opened) || !os.SameFile(before, opened) {
			return nil, ErrHomeUnreadable
		}
	}
	before, err := dir.Lstat("status.json")
	if err != nil {
		return nil, bridgeHomeOpenError(err)
	}
	if bridgeHomeLink(before) {
		return nil, ErrHomeUnreadable
	}
	if !before.Mode().IsRegular() || before.Size() > BridgeStatusLimit {
		return nil, ErrHomeNotOurs
	}
	f, err := dir.Open("status.json")
	if err != nil {
		return nil, bridgeHomeOpenError(err)
	}
	opened, err := f.Stat()
	if err != nil || bridgeHomeLink(opened) || !os.SameFile(before, opened) {
		f.Close()
		return nil, ErrHomeUnreadable
	}
	if !opened.Mode().IsRegular() || opened.Size() > BridgeStatusLimit {
		f.Close()
		return nil, ErrHomeNotOurs
	}
	return f, nil
}
