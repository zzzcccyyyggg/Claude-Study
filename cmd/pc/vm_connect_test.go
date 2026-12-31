package main

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"wscompute/proto"
)

type fakeVMProcess struct {
	code *int
}

func (p fakeVMProcess) Poll() *int { return p.code }

func withVMConnectDeps(t *testing.T, deps vmConnectDeps) {
	t.Helper()
	old := currentVMConnectDeps
	currentVMConnectDeps = deps
	t.Cleanup(func() { currentVMConnectDeps = old })
}

func fakeVMClock() (*time.Time, func() time.Time, func(time.Duration)) {
	now := time.Unix(100, 0)
	return &now, func() time.Time { return now }, func(d time.Duration) { now = now.Add(d) }
}

func TestRunVMConnectStartsAgentAndWaitsForStream(t *testing.T) {
	t.Setenv("PC_SOCKET", "/run/compute/gate.sock")
	var launched string
	statuses := 0
	_, clock, sleep := fakeVMClock()
	withVMConnectDeps(t, vmConnectDeps{
		launch: func(socket string) (vmAgentProcess, error) {
			launched = socket
			return fakeVMProcess{}, nil
		},
		status: func(string) (bool, error) {
			statuses++
			return statuses >= 3, nil
		},
		now:   clock,
		sleep: sleep,
	})
	if err := runVMConnect(); err != nil {
		t.Fatal(err)
	}
	if launched != "/run/compute/gate.sock" || statuses != 3 || !clock().After(time.Unix(100, 0)) {
		t.Fatalf("launch=%q statuses=%d now=%v", launched, statuses, clock())
	}
}

func TestRunVMConnectKeepsExistingStream(t *testing.T) {
	t.Setenv("PC_SOCKET", "/run/compute/gate-2.sock")
	launches := 0
	statuses := 0
	withVMConnectDeps(t, vmConnectDeps{
		launch: func(string) (vmAgentProcess, error) { launches++; return fakeVMProcess{}, nil },
		status: func(string) (bool, error) { statuses++; return true, nil },
		now:    time.Now,
		sleep:  time.Sleep,
	})
	if err := runVMConnect(); err != nil {
		t.Fatal(err)
	}
	if launches != 0 || statuses != 1 {
		t.Fatalf("launches=%d statuses=%d", launches, statuses)
	}
}

func TestRunVMConnectRejectsAgentFailure(t *testing.T) {
	t.Setenv("PC_SOCKET", "/run/compute/gate.sock")
	code := 1
	_, clock, sleep := fakeVMClock()
	withVMConnectDeps(t, vmConnectDeps{
		launch: func(string) (vmAgentProcess, error) { return fakeVMProcess{code: &code}, nil },
		status: func(string) (bool, error) { return false, nil },
		now:    clock,
		sleep:  sleep,
	})
	err := runVMConnect()
	if err == nil || !strings.Contains(err.Error(), "退出码 1") || !clock().Equal(time.Unix(100, 0)) {
		t.Fatalf("failure=%v now=%v", err, clock())
	}
}

func TestRunVMConnectTimesOutWithoutKillingAgent(t *testing.T) {
	t.Setenv("PC_SOCKET", "/run/compute/gate-3.sock")
	launches := 0
	_, clock, sleep := fakeVMClock()
	withVMConnectDeps(t, vmConnectDeps{
		launch: func(string) (vmAgentProcess, error) { launches++; return fakeVMProcess{}, nil },
		status: func(string) (bool, error) { return false, nil },
		now:    clock,
		sleep:  sleep,
	})
	err := runVMConnect()
	if !errors.Is(err, errVMConnectWait) || launches != 1 || clock().Sub(time.Unix(100, 0)) != vmConnectTimeout {
		t.Fatalf("timeout=%v launches=%d elapsed=%v", err, launches, clock().Sub(time.Unix(100, 0)))
	}
}

func TestRunVMConnectAllowsPrebootStates(t *testing.T) {
	base := proto.PcStatus{Online: true, Effective: []string{"native"}, StreamSupported: true}
	for _, state := range []string{"off", "error", "starting", "configuring", "running"} {
		st := base
		st.VMState = state
		if state == "running" {
			st.StreamConnected = true
		}
		if ready, err := validateVMConnectStatus(st); err != nil || ready != st.StreamConnected {
			t.Fatalf("state %s -> ready=%v err=%v", state, ready, err)
		}
	}
	for _, st := range []proto.PcStatus{
		{Online: false},
		{Online: true, Effective: []string{"task"}, StreamSupported: true, VMState: "off"},
		{Online: true, Effective: []string{"native"}, VMState: "off"},
		{Online: true, Effective: []string{"native"}, StreamSupported: true, VMState: "paused"},
	} {
		if _, err := validateVMConnectStatus(st); err == nil {
			t.Fatalf("invalid status accepted: %#v", st)
		}
	}
}

func TestRunVMConnectToleratesAgentLockExitFour(t *testing.T) {
	t.Setenv("PC_SOCKET", "/run/compute/gate.sock")
	code := 4
	statuses := 0
	now, clock, sleep := fakeVMClock()
	withVMConnectDeps(t, vmConnectDeps{
		launch: func(string) (vmAgentProcess, error) { return fakeVMProcess{code: &code}, nil },
		status: func(string) (bool, error) {
			statuses++
			return statuses > 2, nil
		},
		now:   clock,
		sleep: sleep,
	})
	if err := runVMConnect(); err != nil {
		t.Fatal(err)
	}
	if statuses != 3 || !now.After(time.Unix(100, 0)) {
		t.Fatalf("statuses=%d now=%v", statuses, *now)
	}
}

func TestPcAgentCommandIsFixedAndSanitized(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", filepath.Join(t.TempDir(), "cache"))
	t.Setenv("SECRET_TOKEN", "must-not-pass")
	cmd := pcAgentCommand("/run/compute/gate.sock")
	if cmd.Path != pcAgentPath || !reflect.DeepEqual(cmd.Args, []string{pcAgentPath, "--socket", "/run/compute/gate.sock"}) {
		t.Fatalf("command path/args = %q %#v", cmd.Path, cmd.Args)
	}
	if cmd.Dir != string(filepath.Separator) {
		t.Fatalf("working directory = %q", cmd.Dir)
	}
	values := map[string]string{}
	for _, item := range cmd.Env {
		key, value, ok := strings.Cut(item, "=")
		if !ok {
			t.Fatalf("malformed env %q", item)
		}
		values[key] = value
	}
	if values["PATH"] != "/usr/bin:/bin" || values["XDG_CACHE_HOME"] == "" || values["SECRET_TOKEN"] != "" {
		t.Fatalf("sanitized env = %#v", values)
	}
	if _, ok := values["HOME"]; !ok {
		t.Fatal("HOME missing")
	}
	if cmd.Stdin != nil || cmd.Stdout != nil || cmd.Stderr != nil {
		t.Fatal("pc-agent inherited stdio")
	}
}
