//go:build aix || android || darwin || dragonfly || freebsd || hurd || illumos || linux || netbsd || openbsd || solaris

package orca

import (
	"os/exec"
	"syscall"
	"testing"
)

func TestCLIProcessUsesProcessGroup(t *testing.T) {
	cmd := exec.Command("true")
	configureCLIProcess(cmd)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
		t.Fatal("CLI process was not isolated in a process group")
	}
	if cmd.Cancel == nil {
		t.Fatal("CLI process has no group cancellation hook")
	}
	if _, ok := any(cmd.SysProcAttr).(*syscall.SysProcAttr); !ok {
		t.Fatal("unexpected process attributes")
	}
}
