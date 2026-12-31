//go:build linux

package main

import (
	"os/exec"
	"syscall"
)

// The original launcher starts pc-agent in a fresh session so terminal
// signals and the pc process do not accidentally share a process group.
func configurePcAgentCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
