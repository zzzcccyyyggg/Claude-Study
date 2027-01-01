//go:build !windows

package mcpauth

import "os"

func ownerOnly(dir string) error {
	return os.Chmod(dir, 0700)
}
