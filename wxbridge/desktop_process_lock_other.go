//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows)

package wxbridge

import "os"

func openDesktopProcessLock(string) (*os.File, error) {
	return nil, ErrDesktopProcessUnsupported
}
