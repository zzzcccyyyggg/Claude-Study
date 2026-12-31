//go:build !windows && !linux

package workspace

import "os"

func bridgeHomeLink(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }
