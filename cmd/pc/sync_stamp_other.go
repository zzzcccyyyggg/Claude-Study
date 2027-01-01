//go:build !windows && !linux

package main

import "os"

// These targets retain the portable identity, mode, size, mtime and digest
// checks. The archived client and the additional inode checks target Linux.
func syncMetadataOf(_ *os.File, _ os.FileInfo) (syncMetadata, error) {
	return syncMetadata{links: 1}, nil
}
