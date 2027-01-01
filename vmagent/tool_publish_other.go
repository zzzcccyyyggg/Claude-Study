//go:build !linux || (!amd64 && !arm64)

package vmagent

import "os"

// The portable path is used by synthetic tests outside the target Linux VMs.
func atomicToolPublish(*os.Root, string, string, bool) (bool, error) {
	return false, nil
}
