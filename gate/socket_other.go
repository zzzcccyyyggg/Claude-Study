//go:build !linux

package gate

import "os"

// Linux runtime groups and flock are not part of the portable replay.
func socketGroup(_ string) (int, error)             { return -1, nil }
func gateFileLock(_ string) (func(), error)         { return func() {}, nil }
func publishSocket(l *controlListener, _ int) error { return os.Chmod(l.path, 0660) }
