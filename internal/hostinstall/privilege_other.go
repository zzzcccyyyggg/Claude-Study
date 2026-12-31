//go:build !linux

package hostinstall

func runningAsRoot() bool { return false }
