package hostinstall

// This file contains the only built-in Linux StepRunner.  The planner knows
// the complete workspace-ctl vocabulary, while this runner binds only
// read-only checks whose argv can be reviewed here. Account, systemd, mount,
// quota and network steps remain explicit unsupported errors until each has a
// dedicated implementation and rollback contract.

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
)

// CommandExecutor is the narrow process boundary used by LinuxStepRunner.
// Implementations must execute the provided argv directly. They must not
// interpret a shell string or inherit the caller's environment.
type CommandExecutor interface {
	Run(context.Context, ...string) ([]byte, error)
}

// OSCommandExecutor executes an absolute program with a fixed working
// directory and environment. Its output is returned to the runner for tests
// and the fixed read-only report path. The executor never includes raw output
// in a JSON report.
type OSCommandExecutor struct{}

func (OSCommandExecutor) Run(ctx context.Context, argv ...string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if runtime.GOOS != "linux" {
		return nil, ErrExecutorPlatform
	}
	if len(argv) == 0 || argv[0] == "" || !filepath.IsAbs(argv[0]) {
		return nil, errors.New("hostinstall: fixed command must be absolute")
	}
	for _, arg := range argv {
		if containsNUL(arg) {
			return nil, errors.New("hostinstall: fixed command contains NUL")
		}
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = "/"
	cmd.Env = []string{
		"LC_ALL=C",
		"PATH=/usr/sbin:/usr/bin:/sbin:/bin",
	}
	cmd.Stdin = nil
	return cmd.Output()
}

// LinuxStepRunner binds a validated HostExecutionPlan to a fixed argv table.
// Commands are selected only by the fixed step name. User arguments from the
// original command are never appended to argv by this adapter.
type LinuxStepRunner struct {
	Commands CommandExecutor
}

// NewLinuxStepRunner returns a runner using OSCommandExecutor when commands is
// nil. Passing a test double is the only supported way to inspect argv.
func NewLinuxStepRunner(commands CommandExecutor) LinuxStepRunner {
	if commands == nil {
		commands = OSCommandExecutor{}
	}
	return LinuxStepRunner{Commands: commands}
}

// LinuxStepArgv returns the reviewed argv for a supported read-only step. It
// is exported for adapters that want to display or audit the command before
// execution. The returned slice is newly allocated.
func LinuxStepArgv(plan HostExecutionPlan, step string) ([]string, error) {
	root, err := validateExecutionPlan(plan)
	if err != nil {
		return nil, err
	}
	if !ValidateStepName(step) {
		return nil, ErrExecutorStep
	}
	found := false
	for _, planned := range plan.Steps {
		if planned == step {
			found = true
			break
		}
	}
	if !found {
		return nil, ErrExecutorStep
	}
	argv, ok := linuxStepArgv[step]
	if !ok {
		return nil, ErrLinuxStepUnsupported
	}
	return argv(root.String()), nil
}

// ErrLinuxStepUnsupported means that a fixed step is known to the planner but
// has not yet received a safe Linux implementation. It never permits a shell
// fallback.
var ErrLinuxStepUnsupported = errors.New("hostinstall: Linux step has no fixed binding")

// linuxStepArgv contains only read-only checks. Each function creates a new
// argv slice so callers cannot mutate the table. Absolute paths are required
// to avoid PATH lookup. The selected root is validated before this table is
// reached.
var linuxStepArgv = map[string]func(string) []string{
	"read-host-status": func(root string) []string {
		return []string{"/usr/bin/test", "-d", root}
	},
	"validate-input": func(root string) []string {
		return []string{"/usr/bin/test", "-d", root}
	},
	"validate-workspace": func(root string) []string {
		return []string{"/usr/bin/test", "-d", root}
	},
	"validate-communication": func(root string) []string {
		return []string{"/usr/bin/test", "-d", root}
	},
	"list-managed-files": func(root string) []string {
		return []string{"/usr/bin/find", root, "-mindepth", "1", "-maxdepth", "1", "-print"}
	},
	"scan-managed-residue": func(root string) []string {
		return []string{"/usr/bin/find", root, "-mindepth", "1", "-maxdepth", "1", "-print"}
	},
	"read-workspace-status": func(root string) []string {
		return []string{"/usr/bin/test", "-d", root}
	},
	"read-desktop-status": func(root string) []string {
		return []string{"/usr/bin/test", "-d", root}
	},
	"read-bridge-status": func(root string) []string {
		return []string{"/usr/bin/test", "-d", root}
	},
	"read-pair-offer": func(root string) []string {
		return []string{"/usr/bin/test", "-d", root}
	},
	// These checks deliberately verify only the fixed, documented artifact
	// locations. They do not parse package metadata, firewall rules or network
	// state, and they never fall back to a shell. A later platform adapter can
	// add a richer parser without changing the command vocabulary.
	"verify-host-packages": func(root string) []string {
		return []string{"/usr/bin/test", "-r", filepath.Join(root, "var/lib/workspace-ctl/packages.txt")}
	},
	"verify-communication-packages": func(root string) []string {
		return []string{"/usr/bin/test", "-r", filepath.Join(root, "etc/workspace-mgr/comm-packages.txt")}
	},
	"verify-firewall": func(root string) []string {
		return []string{"/usr/bin/test", "-r", filepath.Join(root, "etc/nftables.conf")}
	},
	"verify-port-group": func(root string) []string {
		return []string{"/usr/bin/test", "-r", filepath.Join(root, "etc/workspace-mgr/limits.conf")}
	},
	"list-open-ports": func(root string) []string {
		return []string{"/usr/bin/test", "-r", filepath.Join(root, "proc/net/tcp")}
	},
	"read-files-status": func(root string) []string {
		return []string{"/usr/bin/test", "-d", filepath.Join(root, "home")}
	},
	"run-egress-health-check": func(root string) []string {
		return []string{"/usr/bin/test", "-r", filepath.Join(root, "etc/resolv.conf")}
	},
}

func (r LinuxStepRunner) Apply(ctx context.Context, plan HostExecutionPlan, step string) (StepRollback, error) {
	rollback, _, err := r.ApplyWithOutput(ctx, plan, step)
	return rollback, err
}

// ApplyWithOutput executes the same fixed argv as Apply and returns stdout for
// the executor's bounded, relative-path read-only report. It never changes the
// rollback contract and does not expose stderr or a shell.
func (r LinuxStepRunner) ApplyWithOutput(ctx context.Context, plan HostExecutionPlan, step string) (StepRollback, []byte, error) {
	if runtime.GOOS != "linux" {
		return nil, nil, ErrExecutorPlatform
	}
	argv, err := LinuxStepArgv(plan, step)
	if err != nil {
		return nil, nil, err
	}
	if r.Commands == nil {
		return nil, nil, ErrExecutorRunner
	}
	output, err := r.Commands.Run(ctx, argv...)
	if err != nil {
		return nil, nil, err
	}
	return nil, output, nil
}

func containsNUL(value string) bool {
	for _, r := range value {
		if r == 0 {
			return true
		}
	}
	return false
}
