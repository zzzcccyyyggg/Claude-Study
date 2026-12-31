//go:build aix || android || darwin || dragonfly || freebsd || hurd || illumos || linux || netbsd || openbsd || solaris

package orca

import (
	"os"
	"os/exec"
	"syscall"
)

// configureCLIProcess isolates a CLI invocation in its own process group. A
// trusted assistant binary may start helpers such as a pager or language
// runtime. When the request times out, killing only the direct child would
// leave those helpers running after the queue has already recorded failure.
func configureCLIProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
}
