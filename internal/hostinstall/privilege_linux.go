//go:build linux

package hostinstall

import "os"

func runningAsRoot() bool { return os.Geteuid() == 0 }
