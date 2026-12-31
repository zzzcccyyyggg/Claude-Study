package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestOfflinePlanParsesWithoutHostEffects(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"--offline", "compute", "status", "ws02"}, &out); code != 0 {
		t.Fatalf("exit = %d, output %s", code, out.String())
	}
	var got Plan
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.OK || got.Mode != "offline-plan" || got.Execution != "not-executed" || !got.RequiresRoot || got.HostEffects != "none" || got.Command.Name != "compute" || got.Command.Option != "status" || got.Command.ID != "ws02" || !got.RequiresHostState {
		t.Fatalf("plan = %+v", got)
	}
}

func TestOfflinePlanRejectsRealEntry(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"status", "ws01"}, &out); code != 2 {
		t.Fatalf("exit = %d, output %s", code, out.String())
	}
	var got Failure
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.OK || got.Code != 2 || got.Step != "入口边界" || got.Message == "" {
		t.Fatalf("failure = %+v", got)
	}
}

func TestOfflinePlanKeepsParserDiagnosticsFixed(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"--offline", "set-port", "ws01", "ARGUMENT_MARKER"}, &out); code != 2 {
		t.Fatalf("exit = %d, output %s", code, out.String())
	}
	var got Failure
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Step != "参数校验" || got.Message == "" || bytes.Contains(out.Bytes(), []byte("ARGUMENT_MARKER")) {
		t.Fatalf("failure = %+v", got)
	}
}

func TestTargetPlanUsesExplicitRootWithoutCreatingIt(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "future-root")
	var out bytes.Buffer
	if code := run([]string{"--plan-target", target, "--", "set-port", "ws02", "7768"}, &out); code != 0 {
		t.Fatalf("exit = %d, output %s", code, out.String())
	}
	var got TargetPlan
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.OK || got.Mode != "offline-target-plan" || got.Execution != "not-executed" || got.HostEffects != "none" || !got.RequiresRoot || got.Target != target || got.Command.Name != "set-port" || got.Plan.Target != target || len(got.Plan.Steps) != 4 || !got.Plan.MutatesHost {
		t.Fatalf("target plan = %+v", got)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("target was touched: %v", err)
	}
}

func TestTargetPlanRejectsInvalidTargetAndMissingCommand(t *testing.T) {
	for _, argv := range [][]string{
		{"--plan-target", "relative", "host-status"},
		{"--plan-target", t.TempDir()},
		{"--plan-target", t.TempDir(), "--", "unknown"},
	} {
		var out bytes.Buffer
		if code := run(argv, &out); code != 2 {
			t.Fatalf("argv=%v exit=%d output=%s", argv, code, out.String())
		}
		var got Failure
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.OK || got.Code != 2 || got.Message == "" {
			t.Fatalf("argv=%v failure=%+v", argv, got)
		}
	}
}

func TestTargetRootPlanAlias(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"--target-root", filepath.Join(t.TempDir(), "root"), "--plan", "host-status"}, &out); code != 0 {
		t.Fatalf("exit = %d, output %s", code, out.String())
	}
	var got TargetPlan
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.OK || got.Command.Name != "host-status" || got.Plan.MutatesHost || len(got.Plan.Steps) != 1 {
		t.Fatalf("alias plan = %+v", got)
	}
}

func TestApplyRequiresExplicitCommand(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"--apply-target", filepath.Join(t.TempDir(), "root")}, &out); code != 2 {
		t.Fatalf("exit = %d, output %s", code, out.String())
	}
	var got Failure
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.OK || got.Step != "主机执行" || got.Message == "" {
		t.Fatalf("failure = %+v", got)
	}
}

func TestApplyRejectsUnsupportedMutationWithoutShellFallback(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"--apply-target", t.TempDir(), "set-port", "ws02", "7768"}, &out); code != 3 {
		t.Fatalf("exit = %d, output %s", code, out.String())
	}
	var got Failure
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.OK || got.Step == "" || got.Message == "" {
		t.Fatalf("failure = %+v", got)
	}
}

func TestObserveReadsExplicitRootWithoutHostEffects(t *testing.T) {
	root := t.TempDir()
	name := filepath.Join(root, "etc", "os-release")
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("ID=ubuntu\nVERSION_ID=\"22.04\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run([]string{"--observe", root}, &out); code != 0 {
		t.Fatalf("exit = %d, output %s", code, out.String())
	}
	var got Observation
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.OK || got.Mode != "read-only-observe" || got.Report.Checks["os"].Detail == "" || got.Report.Prepared {
		t.Fatalf("observation = %+v", got)
	}
	if bytes.Contains(out.Bytes(), []byte(root)) {
		t.Fatal("observation leaked the selected local path")
	}
}

func TestObserveRejectsImplicitCurrentRoot(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"--observe"}, &out); code != 2 {
		t.Fatalf("exit = %d, output %s", code, out.String())
	}
	var got Failure
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Step != "观察主机" || got.Message == "" {
		t.Fatalf("failure = %+v", got)
	}
}
