//go:build !unix

package workspace

import "os"

// Windows copies do not expose the original Unix uid or execute bits.
// Retain the synthetic regular-file convention of InspectAgentTree. Platforms
// without a link-count check already fail closed in offlineSingleLink.
func agentTreeOwner(_ os.FileInfo) func(os.FileInfo) bool { return nil }

func agentTreeExecutable(dir *os.Root, name string, info os.FileInfo) bool {
	f, err := dir.OpenFile(name, offlineReadFlags, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	opened, err := f.Stat()
	return err == nil && os.SameFile(info, opened) && offlineSingleLink(f, opened)
}
