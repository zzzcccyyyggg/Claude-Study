package hostinstall

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"wscompute/workspace"
)

type recordingStepRunner struct {
	apply       []string
	rollback    []string
	failOn      string
	rollbackErr bool
}

var errSyntheticStep = errors.New("synthetic step failure")

func (r *recordingStepRunner) Apply(_ context.Context, _ HostExecutionPlan, step string) (StepRollback, error) {
	r.apply = append(r.apply, step)
	if step == r.failOn {
		return nil, errSyntheticStep
	}
	return func(context.Context) error {
		r.rollback = append(r.rollback, step)
		if r.rollbackErr {
			return errors.New("synthetic rollback failure")
		}
		return nil
	}, nil
}

type recordingOutputStepRunner struct {
	recordingStepRunner
	output map[string][]byte
}

type cancelingStepRunner struct {
	cancel        context.CancelFunc
	rollbackErr   error
	rollbackState error
}

func (r *cancelingStepRunner) Apply(_ context.Context, _ HostExecutionPlan, step string) (StepRollback, error) {
	if step == "reload-systemd" {
		r.cancel()
		return nil, context.Canceled
	}
	return func(ctx context.Context) error {
		r.rollbackState = ctx.Err()
		return r.rollbackErr
	}, nil
}

func (r *recordingOutputStepRunner) ApplyWithOutput(ctx context.Context, plan HostExecutionPlan, step string) (StepRollback, []byte, error) {
	rollback, err := r.Apply(ctx, plan, step)
	return rollback, r.output[step], err
}

func testExecutorPlan(t *testing.T, name string) HostExecutionPlan {
	t.Helper()
	plan, err := BuildExecutionPlan(t.TempDir(), workspace.Command{Name: name, ID: "ws01", Port: 7768})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func testExecutorOptions() ExecutorOptions {
	return ExecutorOptions{AllowMutation: true, RequireLinux: false, RequireRoot: false}
}

func TestExecutorRunsFixedStepsAndRollsBackInReverse(t *testing.T) {
	runner := &recordingStepRunner{failOn: "reload-systemd"}
	plan := testExecutorPlan(t, "set-port")
	report, err := (Executor{Runner: runner, Options: testExecutorOptions()}).Execute(context.Background(), plan)
	if err == nil || !errors.Is(err, errSyntheticStep) {
		if err == nil {
			t.Fatal("failed step was accepted")
		}
	}
	if !reflect.DeepEqual(runner.apply, []string{"read-host-status", "validate-workspace", "write-port-config", "reload-systemd"}) {
		t.Fatalf("apply=%v", runner.apply)
	}
	if !reflect.DeepEqual(runner.rollback, []string{"write-port-config", "validate-workspace", "read-host-status"}) {
		t.Fatalf("rollback=%v", runner.rollback)
	}
	if !reflect.DeepEqual(report.RolledBack, []string{"write-port-config", "validate-workspace", "read-host-status"}) {
		t.Fatalf("report rollback=%v", report.RolledBack)
	}
}

func TestExecutorRollbackSurvivesRequestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	runner := &cancelingStepRunner{cancel: cancel}
	options := testExecutorOptions()
	options.RollbackTimeout = 250 * time.Millisecond
	plan := testExecutorPlan(t, "set-port")
	report, err := (Executor{Runner: runner, Options: options}).Execute(ctx, plan)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if runner.rollbackState != nil {
		t.Fatalf("rollback context already canceled: %v", runner.rollbackState)
	}
	if !reflect.DeepEqual(report.RolledBack, []string{"write-port-config", "validate-workspace", "read-host-status"}) {
		t.Fatalf("rollback report = %v", report.RolledBack)
	}
}

func TestExecutorRefusesMutationWithoutExplicitOptIn(t *testing.T) {
	runner := &recordingStepRunner{}
	plan := testExecutorPlan(t, "set-port")
	options := testExecutorOptions()
	options.AllowMutation = false
	_, err := (Executor{Runner: runner, Options: options}).Execute(context.Background(), plan)
	if !errors.Is(err, ErrExecutorDisabled) || len(runner.apply) != 0 {
		t.Fatalf("err=%v apply=%v", err, runner.apply)
	}
}

func TestExecutorAllowsReadOnlyPlanWithInjectedRunner(t *testing.T) {
	runner := &recordingStepRunner{}
	plan := testExecutorPlan(t, "host-status")
	options := testExecutorOptions()
	options.AllowMutation = false
	report, err := (Executor{Runner: runner, Options: options}).Execute(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(runner.apply, []string{"read-host-status"}) || !reflect.DeepEqual(report.Applied, runner.apply) {
		t.Fatalf("apply=%v report=%v", runner.apply, report)
	}
}

func TestExecutorDoesNotStartAfterRequestCancellation(t *testing.T) {
	runner := &recordingStepRunner{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	plan := testExecutorPlan(t, "set-port")
	options := testExecutorOptions()
	if _, err := (Executor{Runner: runner, Options: options}).Execute(ctx, plan); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if len(runner.apply) != 0 {
		t.Fatalf("canceled request started host steps: %v", runner.apply)
	}
}

func TestExecutorReportsFixedReadOnlyEntriesRelativeToTarget(t *testing.T) {
	plan := testExecutorPlan(t, "host-clean")
	runner := &recordingOutputStepRunner{output: map[string][]byte{
		"scan-managed-residue": []byte(filepath.Join(plan.Target, "old-cache") + "\n" + filepath.Join(plan.Target, "file with spaces") + "\n"),
	}}
	options := testExecutorOptions()
	options.AllowMutation = false
	report, err := (Executor{Runner: runner, Options: options}).Execute(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(report.ReadOnlyEntries, []string{"old-cache", "file with spaces"}) {
		t.Fatalf("read-only entries = %#v", report.ReadOnlyEntries)
	}
	if !reflect.DeepEqual(report.Applied, []string{"read-host-status", "scan-managed-residue"}) {
		t.Fatalf("applied = %#v", report.Applied)
	}
}

func TestExecutorDiscardsOutputFromNonListingSteps(t *testing.T) {
	plan := testExecutorPlan(t, "host-status")
	runner := &recordingOutputStepRunner{output: map[string][]byte{
		"read-host-status": []byte("diagnostic-token\n"),
	}}
	options := testExecutorOptions()
	options.AllowMutation = false
	report, err := (Executor{Runner: runner, Options: options}).Execute(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if report.ReadOnlyEntries != nil {
		t.Fatalf("non-listing output was reported: %#v", report.ReadOnlyEntries)
	}
}

func TestExecutorRejectsReadOnlyEntryOutsideTarget(t *testing.T) {
	plan := testExecutorPlan(t, "files-list")
	runner := &recordingOutputStepRunner{output: map[string][]byte{
		"list-managed-files": []byte("/tmp/outside\n"),
	}}
	options := testExecutorOptions()
	options.AllowMutation = false
	report, err := (Executor{Runner: runner, Options: options}).Execute(context.Background(), plan)
	if !errors.Is(err, ErrExecutorOutput) {
		t.Fatalf("error = %v, want ErrExecutorOutput", err)
	}
	if len(report.ReadOnlyEntries) != 0 {
		t.Fatalf("report leaked rejected entries: %#v", report.ReadOnlyEntries)
	}
}

func TestExecutorRejectsTamperedStepsAndMissingTargetBeforeRunner(t *testing.T) {
	runner := &recordingStepRunner{}
	plan := testExecutorPlan(t, "set-port")
	plan.Steps[1] = "exec arbitrary shell"
	options := testExecutorOptions()
	if _, err := (Executor{Runner: runner, Options: options}).Execute(context.Background(), plan); !errors.Is(err, ErrExecutorPlan) {
		t.Fatalf("tampered plan error=%v", err)
	}
	if len(runner.apply) != 0 {
		t.Fatalf("runner was called for tampered plan: %v", runner.apply)
	}
	plan = testExecutorPlan(t, "set-port")
	plan.MutatesHost = false
	if _, err := (Executor{Runner: runner, Options: options}).Execute(context.Background(), plan); !errors.Is(err, ErrExecutorPlan) {
		t.Fatalf("mutating flag downgrade error=%v", err)
	}
	plan = testExecutorPlan(t, "set-port")
	plan.Target = plan.Target + "/missing"
	if _, err := (Executor{Runner: runner, Options: options}).Execute(context.Background(), plan); !errors.Is(err, ErrExecutorPlan) {
		t.Fatalf("missing target error=%v", err)
	}
}

func TestValidateStepNameHasFixedVocabulary(t *testing.T) {
	if !ValidateStepName("reload-systemd") || ValidateStepName("/bin/sh") || ValidateStepName("reload-systemd\x00") {
		t.Fatal("step vocabulary is not fixed")
	}
}
