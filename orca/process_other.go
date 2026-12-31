//go:build !(aix || android || darwin || dragonfly || freebsd || hurd || illumos || linux || netbsd || openbsd || solaris)

package orca

import "os/exec"

// Other targets retain exec.CommandContext's native cancellation behavior.
// The supported deployment targets use process groups in process_unix.go.
func configureCLIProcess(*exec.Cmd) {}
