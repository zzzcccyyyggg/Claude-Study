package main

import (
	"bytes"
	"encoding/json"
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
