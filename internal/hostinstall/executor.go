package hostinstall

// This file is the boundary between the fixed workspace-ctl plan and a
// platform runner.  The planner remains side-effect free.  A caller that has
// explicitly accepted host mutation can inject a StepRunner, while tests can
// use a recording runner without needing root, systemd or a network namespace.

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	ErrExecutorDisabled  = errors.New("hostinstall: host mutation is disabled")
	ErrExecutorPlatform  = errors.New("hostinstall: Linux executor required")
	ErrExecutorPrivilege = errors.New("hostinstall: root privilege required")
	ErrExecutorRunner    = errors.New("hostinstall: no step runner configured")
	ErrExecutorStep      = errors.New("hostinstall: unsupported execution step")
	ErrExecutorPlan      = errors.New("hostinstall: invalid execution plan")
	ErrExecutorOutput    = errors.New("hostinstall: invalid read-only command output")
)

// StepRollback is returned by StepRunner.Apply after a mutating step.  It is
// run in reverse order when a later step fails.  A nil rollback means that the
// step was read-only or that the runner has already restored its state.
type StepRollback func(context.Context) error

// StepRunner is deliberately narrower than os/exec.  Implementations receive
// only a previously validated plan and one of its fixed step names.  They must
// keep all command arguments in code or in a trusted installation manifest.
// User-supplied shell strings are never accepted by this interface.
type StepRunner interface {
	Apply(context.Context, HostExecutionPlan, string) (StepRollback, error)
}

// OutputStepRunner is an optional extension for fixed runners that can return
// the output of a read-only command. Executor still accepts the narrow
// StepRunner interface, so existing adapters remain valid. Implementations
// must return output only from the same fixed argv they used for Apply.
type OutputStepRunner interface {
	StepRunner
	ApplyWithOutput(context.Context, HostExecutionPlan, string) (StepRollback, []byte, error)
}

// ExecutorOptions controls the explicit host boundary.  The zero value is
// read-only and therefore refuses plans that mutate the host.  RequireLinux
// and RequireRoot default to true in NewExecutor.
type ExecutorOptions struct {
	AllowMutation   bool
	RequireLinux    bool
	RequireRoot     bool
	RollbackTimeout time.Duration
}

const defaultRollbackTimeout = 30 * time.Second

// ExecutionReport contains only fixed step names and status. ReadOnlyEntries
// is populated only for the fixed find-based listing steps, and contains
// normalized paths relative to the selected target root. Raw command output,
// absolute paths, tokens and service diagnostics are never included.
type ExecutionReport struct {
	Target          string   `json:"target"`
	Command         string   `json:"command"`
	Applied         []string `json:"applied,omitempty"`
	RolledBack      []string `json:"rolledBack,omitempty"`
	RollbackError   bool     `json:"rollbackError,omitempty"`
	ReadOnlyEntries []string `json:"readOnlyEntries,omitempty"`
}

// Executor consumes a HostExecutionPlan through an injected runner.  It never
// constructs a plan from raw argv and never invokes a shell.
type Executor struct {
	Runner  StepRunner
	Options ExecutorOptions
}

func NewExecutor(runner StepRunner, allowMutation bool) Executor {
	return Executor{
		Runner: runner,
		Options: ExecutorOptions{
			AllowMutation:   allowMutation,
			RequireLinux:    true,
			RequireRoot:     true,
			RollbackTimeout: defaultRollbackTimeout,
		},
	}
}

func validateExecutionPlan(plan HostExecutionPlan) (TargetRoot, error) {
	root, err := NewTargetRoot(plan.Target)
	if err != nil || len(plan.Steps) == 0 || plan.Command.Name == "" {
		return TargetRoot{}, ErrExecutorPlan
	}
	known, ok := hostExecutionSteps[plan.Command.Name]
	if !ok || len(known) != len(plan.Steps) {
		return TargetRoot{}, ErrExecutorPlan
	}
	for i := range known {
		if known[i] != plan.Steps[i] || strings.ContainsRune(plan.Steps[i], '\x00') {
			return TargetRoot{}, ErrExecutorPlan
		}
	}
	mutates := false
	for _, step := range known {
		if stepMutatesHost(step) {
			mutates = true
			break
		}
	}
	if plan.MutatesHost != mutates || !plan.RequiresRoot {
		return TargetRoot{}, ErrExecutorPlan
	}
	return root, nil
}

func stepMutatesHost(step string) bool {
	return strings.HasPrefix(step, "write-") ||
		strings.HasPrefix(step, "remove-") ||
		strings.HasPrefix(step, "apply-") ||
		strings.HasPrefix(step, "create-") ||
		strings.HasPrefix(step, "start-") ||
		strings.HasPrefix(step, "stop-") ||
		step == "reload-systemd"
}

// Execute validates the explicit target immediately before invoking the
// runner.  If a mutating plan fails, previously applied steps are rolled back
// in reverse order.  The original error is returned unless rollback itself
// failed, in which case both errors are joined without exposing command text.
func (e Executor) Execute(ctx context.Context, plan HostExecutionPlan) (ExecutionReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	report := ExecutionReport{Target: plan.Target, Command: plan.Command.Name}
	root, err := validateExecutionPlan(plan)
	if err != nil {
		return report, err
	}
	if e.Options.RequireLinux && runtime.GOOS != "linux" {
		return report, ErrExecutorPlatform
	}
	if e.Options.RequireRoot && !runningAsRoot() {
		return report, ErrExecutorPrivilege
	}
	if plan.MutatesHost && !e.Options.AllowMutation {
		return report, ErrExecutorDisabled
	}
	if e.Runner == nil {
		return report, ErrExecutorRunner
	}
	if err := root.Validate(); err != nil {
		return report, fmt.Errorf("%w: target root", ErrExecutorPlan)
	}
	// Do not let a runner that does not independently observe context
	// cancellation start the first host step after the request has already
	// been canceled. In particular this keeps an explicit --apply request
	// side-effect free when its caller times out before dispatch.
	if err := ctx.Err(); err != nil {
		return report, err
	}

	type appliedStep struct {
		name     string
		rollback StepRollback
	}
	var applied []appliedStep
	for _, step := range plan.Steps {
		rollback, output, applyErr := applyStep(ctx, e.Runner, plan, step)
		if applyErr == nil {
			var entries []string
			entries, applyErr = normalizeReadOnlyEntries(plan, step, output)
			if applyErr == nil {
				report.ReadOnlyEntries = append(report.ReadOnlyEntries, entries...)
			}
		}
		if applyErr != nil {
			rollbackCtx, cancel := e.rollbackContext(ctx)
			for i := len(applied) - 1; i >= 0; i-- {
				if applied[i].rollback == nil {
					continue
				}
				if rollbackErr := applied[i].rollback(rollbackCtx); rollbackErr != nil {
					report.RollbackError = true
				}
				report.RolledBack = append(report.RolledBack, applied[i].name)
			}
			cancel()
			if report.RollbackError {
				return report, errors.Join(applyErr, errors.New("hostinstall: rollback failed"))
			}
			return report, applyErr
		}
		applied = append(applied, appliedStep{name: step, rollback: rollback})
		report.Applied = append(report.Applied, step)
	}
	return report, nil
}

// rollbackContext deliberately detaches cleanup from a canceled request. A
// host change may have completed immediately before a later step observes
// cancellation. Reusing the canceled request context would skip the inverse
// steps and leave a partially-applied installation behind. The cleanup still
// has a hard bound so a broken platform adapter cannot hang the controller.
func (e Executor) rollbackContext(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := e.Options.RollbackTimeout
	if timeout <= 0 {
		timeout = defaultRollbackTimeout
	}
	return context.WithTimeout(context.WithoutCancel(ctx), timeout)
}

func applyStep(ctx context.Context, runner StepRunner, plan HostExecutionPlan, step string) (StepRollback, []byte, error) {
	if outputRunner, ok := runner.(OutputStepRunner); ok {
		return outputRunner.ApplyWithOutput(ctx, plan, step)
	}
	rollback, err := runner.Apply(ctx, plan, step)
	return rollback, nil, err
}

const maxReadOnlyOutputBytes = 16 << 20

// normalizeReadOnlyEntries turns the output of the two fixed find bindings
// into relative paths. Output from every other step is discarded. Keeping the
// parser here means a custom runner cannot accidentally put arbitrary command
// diagnostics into the JSON report.
func normalizeReadOnlyEntries(plan HostExecutionPlan, step string, output []byte) ([]string, error) {
	if step != "list-managed-files" && step != "scan-managed-residue" {
		return nil, nil
	}
	if len(output) == 0 {
		return nil, nil
	}
	if len(output) > maxReadOnlyOutputBytes || !utf8.Valid(output) {
		return nil, ErrExecutorOutput
	}
	root, err := NewTargetRoot(plan.Target)
	if err != nil {
		return nil, ErrExecutorPlan
	}
	text := string(output)
	if !strings.HasSuffix(text, "\n") {
		return nil, ErrExecutorOutput
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	entries := make([]string, 0, len(lines))
	for _, line := range lines {
		if line == "" || strings.ContainsRune(line, '\r') {
			return nil, ErrExecutorOutput
		}
		for _, r := range line {
			if unicode.IsControl(r) {
				return nil, ErrExecutorOutput
			}
		}
		if !filepath.IsAbs(line) || filepath.Clean(line) != line {
			return nil, ErrExecutorOutput
		}
		relative, err := filepath.Rel(root.String(), line)
		if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
			return nil, ErrExecutorOutput
		}
		entries = append(entries, filepath.ToSlash(relative))
	}
	return entries, nil
}

// ValidateStepName is provided to platform adapters that expose their own
// fixed command table.  It prevents a user-supplied step from becoming an
// arbitrary executable selector.
func ValidateStepName(name string) bool {
	if name == "" || strings.ContainsRune(name, '\x00') {
		return false
	}
	for _, steps := range hostExecutionSteps {
		for _, step := range steps {
			if step == name {
				return true
			}
		}
	}
	return false
}
