package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"wscompute/internal/recoveredstation/proto"
)

func TestCedarRPC(t *testing.T) {
	s := station{root: t.TempDir(), dir: t.TempDir(), tiers: []string{"task", "script", "native"}, name: "Cedar"}
	f := filepath.Join(s.root, "synthetic.csv")
	if e := os.WriteFile(f, []byte("date,close,s\n2024-01-01,1,A\n2024-01-02,2,A\n2024-01-03,3,B\n2024-01-04,6,B\n2024-01-05,9,B\n"), 0600); e != nil {
		t.Fatal(e)
	}
	check := func(op, name, want string, a ...string) {
		t.Helper()
		body, _ := json.Marshal(operation{Op: op, Name: name, Args: a})
		r := s.handle(context.Background(), proto.Frame{Body: body}, nil)
		if !strings.Contains(string(r.Body), want) {
			t.Fatalf("%s %s", name, r.Body)
		}
	}
	check("task", "summary", `"sum":18`, "synthetic.csv", "close", "s")
	check("task", "batch", "results_in_input_order", "close", "synthetic.csv", "synthetic.csv")
	check("task", "backtest", `"return_pct":200`, "synthetic.csv", "close", "1", "2", "0")
	check("task", "grid", `"combinations":2`, "synthetic.csv", "close", "1", "2,3", "10")
	check("task", "summary", "invalid_path", "../outside.csv", "close")
	check("task", "grid", "bad_request", "synthetic.csv", "close", "1;calc", "2", "0")
	check("task", "backtest", "invalid_data", "synthetic.csv", "close", "2", "1", "0")
	for _, op := range []string{"cmd", "job.start", "script", "native"} {
		check(op, "", "tier_denied")
	}
	s.computing.Store(true)
	check("task", "summary", "busy", "synthetic.csv", "close")
	s.computing.Store(false)
	if e := os.Truncate(f, cedarBytes+1); e != nil {
		t.Fatal(e)
	}
	check("task", "summary", "input_limit", "synthetic.csv", "close")
	s.paused.Store(true)
	check("task", "grid", "paused")
	raw, e := os.ReadFile(filepath.Join(s.dir, "audit-ai.jsonl"))
	if e != nil || strings.Contains(string(raw), "synthetic.csv") {
		t.Fatal("audit leaked data")
	}
}
