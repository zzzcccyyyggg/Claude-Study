package station

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

type vmCommandCall struct{ args []string }
type recordingVMExecutor struct {
	calls  []vmCommandCall
	output []byte
	err    error
}

func (e *recordingVMExecutor) Run(_ context.Context, args ...string) ([]byte, error) {
	e.calls = append(e.calls, vmCommandCall{args: append([]string{}, args...)})
	return append([]byte{}, e.output...), e.err
}

func TestVirshVMRunnerEnsureAndStopUseFixedCommands(t *testing.T) {
	e := &recordingVMExecutor{output: []byte("shut off\n")}
	r := &VirshVMRunner{Exec: e}
	if got, err := r.Ensure(context.Background(), VMTarget{Name: "ws01-vm"}); err != nil || got != VMStateRunning {
		t.Fatalf("ensure state=%q err=%v", got, err)
	}
	want := []vmCommandCall{{args: []string{"domstate", "ws01-vm"}}, {args: []string{"start", "ws01-vm"}}}
	if !reflect.DeepEqual(e.calls, want) {
		t.Fatalf("calls=%#v", e.calls)
	}
	if err := r.Stop(context.Background(), VMTarget{Name: "ws01-vm"}, false); err != nil {
		t.Fatal(err)
	}
	if err := r.Stop(context.Background(), VMTarget{Name: "ws01-vm"}, true); err != nil {
		t.Fatal(err)
	}
	want = append(want, vmCommandCall{args: []string{"shutdown", "ws01-vm"}}, vmCommandCall{args: []string{"destroy", "ws01-vm"}})
	if !reflect.DeepEqual(e.calls, want) {
		t.Fatalf("stop calls=%#v", e.calls)
	}
}

func TestVirshVMRunnerRejectsTargetInjectionAndUnknownState(t *testing.T) {
	e := &recordingVMExecutor{output: []byte("running\n")}
	r := &VirshVMRunner{Exec: e}
	for _, name := range []string{"", "-bad", "ws;rm", "ws/01", "ws\x00"} {
		if _, err := r.State(context.Background(), VMTarget{Name: name}); !errors.Is(err, ErrVMTarget) {
			t.Fatalf("name %q err=%v", name, err)
		}
	}
	e.output = []byte("mystery\n")
	if _, err := r.State(context.Background(), VMTarget{Name: "ws01"}); !errors.Is(err, ErrVMState) {
		t.Fatalf("unknown state err=%v", err)
	}
}

func TestVirshVMRunnerEnsureRefusesPausedAndWaitStoppedCancellation(t *testing.T) {
	e := &recordingVMExecutor{output: []byte("paused\n")}
	r := &VirshVMRunner{Exec: e}
	if _, err := r.Ensure(context.Background(), VMTarget{Name: "ws01"}); err == nil {
		t.Fatal("paused guest was ensured")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.WaitStopped(ctx, VMTarget{Name: "ws01"}, 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("wait error=%v", err)
	}
}

func TestVirshVMRunnerWaitStoppedRejectsFaultedStates(t *testing.T) {
	for _, state := range []string{"paused\n", "crashed\n"} {
		e := &recordingVMExecutor{output: []byte(state)}
		r := &VirshVMRunner{Exec: e}
		if err := r.WaitStopped(context.Background(), VMTarget{Name: "ws01"}, 10*time.Millisecond); err == nil {
			t.Fatalf("state %q was treated as stopped", state)
		}
		if len(e.calls) != 1 {
			t.Fatalf("state %q polled %d times", state, len(e.calls))
		}
	}
}

func TestOSVMCommandExecutorRejectsUnsafePathAndNilWaitContext(t *testing.T) {
	for _, path := range []string{"relative", "/usr/bin/virsh\n", "/usr/bin/virsh\x00"} {
		if _, err := (OSVMCommandExecutor{VirshPath: path}).Run(context.Background(), "domstate", "ws01"); !errors.Is(err, ErrVMTarget) {
			t.Fatalf("path %q err=%v", path, err)
		}
	}
	e := &recordingVMExecutor{output: []byte("shut off\n")}
	r := &VirshVMRunner{Exec: e}
	if err := r.WaitStopped(nil, VMTarget{Name: "ws01"}, 10); err != nil {
		t.Fatalf("nil context wait=%v", err)
	}
}
