package station

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// VMTarget names an already-installed guest managed by the host hypervisor.
// The runner never accepts a disk path, shell fragment or arbitrary subcommand.
type VMTarget struct{ Name string }

type VMState string

const (
	VMStateOff      VMState = "off"
	VMStateRunning  VMState = "running"
	VMStatePaused   VMState = "paused"
	VMStateStopping VMState = "stopping"
	VMStateCrashed  VMState = "crashed"
)

var (
	ErrVMRunnerUnsupported = errors.New("vm lifecycle runner requires a Linux host")
	ErrVMTarget            = errors.New("invalid VM target")
	ErrVMState             = errors.New("unrecognized VM state")
)

// VMCommandExecutor is injected by tests or an explicit host broker. Guest
// requests never get direct access to this interface.
type VMCommandExecutor interface {
	Run(context.Context, ...string) ([]byte, error)
}

// OSVMCommandExecutor runs a fixed virsh executable with a fixed environment.
// It has no shell, inherited stdin, or inherited environment.
type OSVMCommandExecutor struct{ VirshPath string }

func (e OSVMCommandExecutor) Run(ctx context.Context, args ...string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	path := e.VirshPath
	if path == "" {
		path = "/usr/bin/virsh"
	}
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "\x00\r\n") {
		return nil, ErrVMTarget
	}
	if runtime.GOOS != "linux" {
		return nil, ErrVMRunnerUnsupported
	}
	for _, arg := range args {
		if arg == "" || strings.ContainsAny(arg, "\x00\r\n") {
			return nil, ErrVMTarget
		}
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	out, err := cmd.Output()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		return nil, err
	}
	if len(out) > 4096 {
		return nil, errors.New("virsh output is too large")
	}
	return out, nil
}

// VirshVMRunner is a narrow host lifecycle adapter for an already-installed
// guest. It does not create images, edit XML, expose a desktop, or pair a PC.
type VirshVMRunner struct{ Exec VMCommandExecutor }

func NewVirshVMRunner() *VirshVMRunner { return &VirshVMRunner{Exec: OSVMCommandExecutor{}} }

func validateVMTarget(target VMTarget) error {
	if len(target.Name) == 0 || len(target.Name) > 64 || strings.HasPrefix(target.Name, "-") || strings.ContainsRune(target.Name, 0) {
		return ErrVMTarget
	}
	for _, r := range target.Name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("._-", r) {
			continue
		}
		return ErrVMTarget
	}
	return nil
}

func (r *VirshVMRunner) executor() (VMCommandExecutor, error) {
	if r == nil || r.Exec == nil {
		return nil, errors.New("vm lifecycle runner is not configured")
	}
	return r.Exec, nil
}

func (r *VirshVMRunner) State(ctx context.Context, target VMTarget) (VMState, error) {
	if err := validateVMTarget(target); err != nil {
		return "", err
	}
	e, err := r.executor()
	if err != nil {
		return "", err
	}
	out, err := e.Run(ctx, "domstate", target.Name)
	if err != nil {
		return "", err
	}
	return parseVirshState(string(out))
}

func parseVirshState(raw string) (VMState, error) {
	switch text := strings.ToLower(strings.TrimSpace(raw)); text {
	case "running":
		return VMStateRunning, nil
	case "paused":
		return VMStatePaused, nil
	case "in shutdown", "shutting down", "shutdown":
		return VMStateStopping, nil
	case "shut off", "shutoff", "off":
		return VMStateOff, nil
	case "crashed", "pmsuspended":
		return VMStateCrashed, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrVMState, text)
	}
}

func (r *VirshVMRunner) Start(ctx context.Context, target VMTarget) error {
	if err := validateVMTarget(target); err != nil {
		return err
	}
	e, err := r.executor()
	if err != nil {
		return err
	}
	_, err = e.Run(ctx, "start", target.Name)
	return err
}

// Stop requests orderly shutdown. force=true uses explicit libvirt destroy.
func (r *VirshVMRunner) Stop(ctx context.Context, target VMTarget, force bool) error {
	if err := validateVMTarget(target); err != nil {
		return err
	}
	e, err := r.executor()
	if err != nil {
		return err
	}
	op := "shutdown"
	if force {
		op = "destroy"
	}
	_, err = e.Run(ctx, op, target.Name)
	return err
}

// Ensure starts an already-installed guest only when it is shut off.
func (r *VirshVMRunner) Ensure(ctx context.Context, target VMTarget) (VMState, error) {
	state, err := r.State(ctx, target)
	if err != nil {
		return "", err
	}
	switch state {
	case VMStateRunning:
		return state, nil
	case VMStateOff:
		if err := r.Start(ctx, target); err != nil {
			return "", err
		}
		return VMStateRunning, nil
	default:
		return "", fmt.Errorf("cannot ensure VM from state %s", state)
	}
}

// WaitStopped observes a bounded shutdown. The caller owns the context timeout.
func (r *VirshVMRunner) WaitStopped(ctx context.Context, target VMTarget, interval time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if interval <= 0 || interval > time.Minute {
		return ErrVMTarget
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for {
		state, err := r.State(ctx, target)
		if err != nil {
			return err
		}
		switch state {
		case VMStateOff:
			return nil
		case VMStatePaused, VMStateCrashed:
			// These states cannot become stopped as a consequence of an
			// orderly shutdown poll. Return immediately so callers can surface
			// the guest fault instead of waiting for their whole timeout.
			return fmt.Errorf("cannot wait for VM from state %s", state)
		}
		t := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}
