//go:build !windows

package main

import "os"

// replaceAtomic uses the filesystem rename primitive. On Unix this replaces
// the destination in one operation, preserving the control file's atomic
// update contract.
func replaceAtomic(oldName, newName string) error {
	return os.Rename(oldName, newName)
}
