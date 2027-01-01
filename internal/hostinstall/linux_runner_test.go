package hostinstall

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"wscompute/workspace"
)

type recordingCommandExecutor struct {
	argv []string
	data []byte
	err  error
}

func (r *recordingCommandExecutor) Run(_ context.Context, argv ...string) ([]byte, error) {
	r.argv = append([]string(nil), argv...)
	return r.data, r.err
}

func TestLinuxStepArgvUsesOnlyFixedArguments(t *testing.T) {
	plan, err := BuildExecutionPlan(t.TempDir(), workspace.Command{
		Name: "files-list",
		ID:   "ws02",
	})
	if err != nil {
		t.Fatal(err)
	}
	argv, err := LinuxStepArgv(plan, "list-managed-files")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/usr/bin/find", plan.Target, "-mindepth", "1", "-maxdepth", "1", "-print"}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("argv = %#v, want %#v", argv, want)
	}
	argv[1] = "changed"
	again, err := LinuxStepArgv(plan, "list-managed-files")
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(argv, again) || again[1] != plan.Target {
		t.Fatalf("argv table was mutable: %#v", again)
	}
}

func TestLinuxStepArgvRejectsKnownButUnboundMutation(t *testing.T) {
	plan, err := BuildExecutionPlan(t.TempDir(), workspace.Command{Name: "set-port", ID: "ws02"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LinuxStepArgv(plan, "write-port-config"); !errors.Is(err, ErrLinuxStepUnsupported) {
		t.Fatalf("error = %v, want ErrLinuxStepUnsupported", err)
	}
}

func TestLinuxStepArgvRejectsStepOutsidePlan(t *testing.T) {
	plan, err := BuildExecutionPlan(t.TempDir(), workspace.Command{Name: "host-status"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LinuxStepArgv(plan, "read-workspace-status"); !errors.Is(err, ErrExecutorStep) {
		t.Fatalf("error = %v, want ErrExecutorStep", err)
	}
}

func TestLinuxStepArgvBindsReadOnlyHostArtifacts(t *testing.T) {
	target := t.TempDir()
	checks := []struct {
		command string
		step    string
		rel     string
		mode    string
	}{
		{"host-packages", "verify-host-packages", "var/lib/workspace-ctl/packages.txt", "-r"},
		{"comm-packages", "verify-communication-packages", "etc/workspace-mgr/comm-packages.txt", "-r"},
		{"fw-compat", "verify-firewall", "etc/nftables.conf", "-r"},
		{"port-group", "verify-port-group", "etc/workspace-mgr/limits.conf", "-r"},
		{"open-ports-list", "list-open-ports", "proc/net/tcp", "-r"},
		{"files-info", "read-files-status", "home", "-d"},
		{"test-egress", "run-egress-health-check", "etc/resolv.conf", "-r"},
	}
	for _, check := range checks {
		plan, err := BuildExecutionPlan(target, workspace.Command{Name: check.command, ID: "ws02"})
		if err != nil {
			t.Fatal(err)
		}
		got, err := LinuxStepArgv(plan, check.step)
		if err != nil {
			t.Fatalf("%s: %v", check.step, err)
		}
		want := []string{"/usr/bin/test", check.mode, filepath.Join(plan.Target, filepath.FromSlash(check.rel))}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s argv=%#v want %#v", check.step, got, want)
		}
	}
}

func TestLinuxStepRunnerUsesInjectedExecutor(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("LinuxStepRunner is Linux-only")
	}
	plan, err := BuildExecutionPlan(t.TempDir(), workspace.Command{Name: "host-status"})
	if err != nil {
		t.Fatal(err)
	}
	commands := &recordingCommandExecutor{data: []byte("ignored")}
	runner := NewLinuxStepRunner(commands)
	rollback, err := runner.Apply(context.Background(), plan, "read-host-status")
	if err != nil {
		t.Fatal(err)
	}
	if rollback != nil {
		t.Fatal("read-only step returned rollback")
	}
	want := []string{"/usr/bin/test", "-d", plan.Target}
	if !reflect.DeepEqual(commands.argv, want) {
		t.Fatalf("argv = %#v, want %#v", commands.argv, want)
	}
}

func TestLinuxStepRunnerBindsHostCleanScanReadOnly(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("LinuxStepRunner is Linux-only")
	}
	plan, err := BuildExecutionPlan(t.TempDir(), workspace.Command{Name: "host-clean"})
	if err != nil {
		t.Fatal(err)
	}
	commands := &recordingCommandExecutor{}
	rollback, err := NewLinuxStepRunner(commands).Apply(context.Background(), plan, "scan-managed-residue")
	if err != nil {
		t.Fatal(err)
	}
	if rollback != nil {
		t.Fatal("read-only host-clean scan returned rollback")
	}
	want := []string{"/usr/bin/find", plan.Target, "-mindepth", "1", "-maxdepth", "1", "-print"}
	if !reflect.DeepEqual(commands.argv, want) {
		t.Fatalf("argv = %#v, want %#v", commands.argv, want)
	}
}

func TestLinuxStepRunnerReturnsFixedReadOnlyOutput(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("LinuxStepRunner is Linux-only")
	}
	plan, err := BuildExecutionPlan(t.TempDir(), workspace.Command{Name: "files-list", ID: "ws02"})
	if err != nil {
		t.Fatal(err)
	}
	commands := &recordingCommandExecutor{data: []byte(plan.Target + "/managed\n")}
	rollback, output, err := NewLinuxStepRunner(commands).ApplyWithOutput(context.Background(), plan, "list-managed-files")
	if err != nil {
		t.Fatal(err)
	}
	if rollback != nil || string(output) != string(commands.data) {
		t.Fatalf("rollback=%v output=%q", rollback, output)
	}
}

func TestLinuxStepRunnerDoesNotFallbackToShell(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("LinuxStepRunner is Linux-only")
	}
	plan, err := BuildExecutionPlan(t.TempDir(), workspace.Command{Name: "set-port", ID: "ws02"})
	if err != nil {
		t.Fatal(err)
	}
	commands := &recordingCommandExecutor{}
	_, err = NewLinuxStepRunner(commands).Apply(context.Background(), plan, "write-port-config")
	if !errors.Is(err, ErrLinuxStepUnsupported) {
		t.Fatalf("error = %v, want ErrLinuxStepUnsupported", err)
	}
	if commands.argv != nil {
		t.Fatalf("unsupported step invoked command: %#v", commands.argv)
	}
}

func TestLinuxStepRunnerPropagatesCommandFailureWithoutOutput(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("LinuxStepRunner is Linux-only")
	}
	plan, err := BuildExecutionPlan(t.TempDir(), workspace.Command{Name: "host-status"})
	if err != nil {
		t.Fatal(err)
	}
	commands := &recordingCommandExecutor{data: []byte("secret output"), err: errors.New("command failed")}
	_, err = NewLinuxStepRunner(commands).Apply(context.Background(), plan, "read-host-status")
	if err == nil || !errors.Is(err, commands.err) {
		t.Fatalf("error = %v, want command failure", err)
	}
}
