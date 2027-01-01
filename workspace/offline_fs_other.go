//go:build !unix && !windows

package workspace

import "os"

const offlineReadFlags = os.O_RDONLY

// Reject file changes if the platform cannot verify the link count.
func offlineSingleLink(_ *os.File, _ os.FileInfo) bool { return false }
