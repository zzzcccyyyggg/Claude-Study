//go:build unix

package workspace

import (
	"os"
	"syscall"
)

func agentTreeOwner(home os.FileInfo) func(os.FileInfo) bool {
	base, ok := home.Sys().(*syscall.Stat_t)
	return func(info os.FileInfo) bool {
		item, valid := info.Sys().(*syscall.Stat_t)
		return ok && valid && base.Uid == item.Uid
	}
}

// No executable bytes are opened or read. The metadata came from Lstat in
// the pinned parent directory.
func agentTreeExecutable(_ *os.Root, _ string, info os.FileInfo) bool {
	return info.Mode()&0111 != 0 && offlineSingleLink(nil, info)
}
