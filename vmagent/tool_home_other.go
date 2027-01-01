//go:build !linux

package vmagent

import "os"

const toolReadFlags = os.O_RDONLY

func toolOwner(os.FileInfo) bool { return true }

func toolFileOwner(os.FileInfo) bool { return true }

// ToolProxyHelper has no system home on non-Linux replay hosts.
func ToolProxyHelper() int { return 64 }
