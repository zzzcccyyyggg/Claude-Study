package workspace

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func orcaRecords() []Record {
	return []Record{{ID: "ws02", State: "running", Role: Comm}, {ID: "ws01", State: "running", Role: Work}, {ID: "ws03", State: "stopped", Role: Work}}
}

func orcaFixture() OrcaRuntimeInput {
	return OrcaRuntimeInput{Now: 123, Installed: orcaText("1.4.249-1"), Latest: orcaText("1.4.297"), SHA256: strings.Repeat("a", 64),
		Units: map[string]OrcaUnitObservation{
			"ws01": {MainPID: 12, Exe: "/opt/Orca/app (deleted)"},
			"ws02": {MainPID: 21, Path: orcaText("before"), Template: orcaText("Environment=PATH=expected"), Current: orcaText("Environment=PATH=before")},
			"ws03": {MainPID: 31, Exe: "/opt/Orca/app (deleted)", Template: orcaText("updated"), Current: orcaText("old")},
		}}
}
func orcaStatus(t *testing.T, r *OrcaRuntime, q OrcaRuntimeInput) OrcaRuntimeStatus {
	t.Helper()
	got, e := r.Apply("status", q, orcaRecords())
	must(t, e)
	return got.(OrcaRuntimeStatus)
}

func TestOrcaRuntimeVersionAndCache(t *testing.T) {
	var r OrcaRuntime
	q := orcaFixture()
	empty := orcaStatus(t, &r, OrcaRuntimeInput{Now: 99})
	if r.Revision() != 0 || empty.CheckedAt != nil || empty.Installed != nil || empty.Latest != nil || !empty.Ready || empty.Newer || empty.Job != nil || len(empty.Stale) != 0 {
		t.Fatal(empty)
	}
	for _, pair := range [][2]string{{"1.2.0.0", "1.2"}, {"v2.3", "1.0"}, {"2.1", "unknown"}, {"1.04.0-1", "1.4"}} {
		if OrcaNewer(pair[0], pair[1]) {
			t.Fatal(pair)
		}
	}
	if !OrcaNewer("1.10.1-rc1", "1.9.8") {
		t.Fatal("lexical version order")
	}
	view := orcaStatus(t, &r, q)
	if !slices.Equal(view.Stale, []string{"ws01", "ws02"}) || !view.Newer || *view.CheckedAt != 123 {
		t.Fatal(view)
	}
	*view.Installed = "0"
	*view.Latest = "0"
	rev := r.Revision()
	peek := orcaStatus(t, &r, OrcaRuntimeInput{Now: 9999})
	if *peek.Installed != "1.4.249-1" || *peek.Latest != "1.4.297" || r.Revision() != rev {
		t.Fatal(peek)
	}
	if got := orcaStatus(t, &r, OrcaRuntimeInput{Now: 1922, LookupFailed: true}); *got.CheckedAt != 123 {
		t.Fatal(got)
	}
	if got := orcaStatus(t, &r, OrcaRuntimeInput{Now: 1923, LookupFailed: true}); got.Latest != nil || *got.CheckedAt != 1923 {
		t.Fatal(got)
	}
	q.Now = 2222
	if got := orcaStatus(t, &r, q); got.Latest != nil {
		t.Fatal(got)
	}
	q.Now = 2223
	if got := orcaStatus(t, &r, q); got.Latest == nil {
		t.Fatal(got)
	}
	r.Forget("ws01")
	if got := orcaStatus(t, &r, OrcaRuntimeInput{}); !slices.Equal(got.Stale, []string{"ws02"}) {
		t.Fatal(got)
	}
}

func TestOrcaRuntimeAdmissionAndRun(t *testing.T) {
	var r OrcaRuntime
	records := orcaRecords()
	_, e := r.Apply("run", OrcaRuntimeInput{}, records)
	wantSetupError(t, e, 3, orcaStep)
	_, e = r.Apply("update", OrcaRuntimeInput{}, records)
	wantSetupError(t, e, 6, orcaStep)
	q := orcaFixture()
	got, e := r.Apply("update", q, records)
	must(t, e)
	u := got.(OrcaRuntimeUpdate)
	if !u.Started || !slices.Equal(u.Restart, []string{"ws01", "ws02"}) || u.To != "1.4.297" {
		t.Fatal(u)
	}
	u.Restart[0] = "ws08"
	for _, op := range []string{"update", "restart-stale"} {
		_, e = r.Apply(op, OrcaRuntimeInput{}, records)
		wantSetupError(t, e, 5, orcaStep)
	}
	s := orcaStatus(t, &r, OrcaRuntimeInput{Now: 8000, LookupFailed: true})
	if s.Job.State != "running" || s.Job.Restart[0] != "ws01" || s.Latest == nil || len(s.Stale) != 0 {
		t.Fatal(s)
	}
	records[0].State = "stopped"
	out, e := r.Apply("run", OrcaRuntimeInput{}, records)
	must(t, e)
	res := out.(OrcaRuntimeRun)
	if !res.OK || *res.Installed != u.To || !slices.Equal(res.Restarted, []string{"ws01"}) {
		t.Fatal(res)
	}
	s = orcaStatus(t, &r, OrcaRuntimeInput{})
	if s.Job.State != "done" || len(s.Job.Lines) != 5 || s.Newer || !slices.Equal(s.Stale, []string{"ws02"}) {
		t.Fatal(s)
	}
	_, e = r.Apply("update", OrcaRuntimeInput{}, records)
	wantSetupError(t, e, 3, orcaStep)
}

func TestOrcaRuntimeRecovery(t *testing.T) {
	records := orcaRecords()
	for _, tc := range []struct {
		q        OrcaRuntimeInput
		expected string
		ops      []string
	}{
		{OrcaRuntimeInput{FetchFailed: true}, "1.4.249-1", []string{"fetch"}},
		{OrcaRuntimeInput{InstallFailed: true}, "1.4.249-1", []string{"fetch", "stop-proxy", "stop-service", "stop-proxy", "stop-service", "install", "resume", "resume"}},
		{OrcaRuntimeInput{Units: map[string]OrcaUnitObservation{"ws01": {PauseFailed: true}, "ws02": {ResumeFailed: true}}}, "1.4.297", []string{"fetch", "stop-proxy", "stop-service", "recover-proxy", "verify-entry", "stop-proxy", "stop-service", "install", "resume"}},
	} {
		var r OrcaRuntime
		_, e := r.Apply("update", orcaFixture(), records)
		must(t, e)
		_, e = r.Apply("run", tc.q, records)
		wantSetupError(t, e, 6, orcaStep)
		s := orcaStatus(t, &r, OrcaRuntimeInput{})
		if s.Job.State != "failed" || *s.Installed != tc.expected || !reflect.DeepEqual(records, orcaRecords()) {
			t.Fatal(s)
		}
		var ops []string
		for _, step := range r.Trace() {
			ops = append(ops, step.Action)
		}
		if !slices.Equal(ops, tc.ops) {
			t.Fatal(ops)
		}
		if len(tc.q.Units) > 0 && (len(s.Running) != 1 || len(s.Job.Lines) > 12 || !strings.Contains(s.Job.Lines[len(s.Job.Lines)-1], "ws02")) {
			t.Fatal(s)
		}
	}
}

func TestOrcaRuntimeStaleRefresh(t *testing.T) {
	var r OrcaRuntime
	q := orcaFixture()
	got, e := r.Apply("restart-stale", q, orcaRecords())
	must(t, e)
	out := got.(OrcaRuntimeRestart)
	if !slices.Equal(out.Restarted, []string{"ws01", "ws02"}) || !slices.Equal(out.Rewritten, []string{"ws02", "ws03"}) {
		t.Fatal(out)
	}
	got, e = r.Apply("restart-stale", OrcaRuntimeInput{}, orcaRecords())
	must(t, e)
	if res := got.(OrcaRuntimeRestart); len(res.Restarted)+len(res.Rewritten) != 0 {
		t.Fatal(res)
	}
	newJob := json.RawMessage(`{"to":"1.2.3","sha256":"` + strings.Repeat("b", 64) + `","from":"1.0","startedAt":0,"restart":["ws01",false,"ws09","ws04"]}`)
	js := orcaStatus(t, &r, OrcaRuntimeInput{Job: newJob, ActiveState: "deactivating", Lines: []string{"ignore", "[orca-runtime] " + strings.Repeat("测", 400)}})
	if js.Job.State != "running" || len(js.Job.Lines) != 1 || len([]rune(js.Job.Lines[0])) != 300 || !slices.Equal(js.Job.Restart, []string{"ws01", "ws04"}) {
		t.Fatal(js.Job)
	}
}

func TestOrcaRuntimeEntryAndRecovery(t *testing.T) {
	var r OrcaRuntime
	_, err := r.Apply("update", orcaFixture(), orcaRecords())
	must(t, err)
	q := OrcaRuntimeInput{Units: map[string]OrcaUnitObservation{
		"ws01": {PauseFailed: true, ProxyStartFailed: true},
		"ws02": {ResumeFailed: true},
	}}
	_, err = r.Apply("run", q, orcaRecords())
	wantSetupError(t, err, 6, orcaStep)
	if !r.Down("ws01") || !r.Down("ws02") || r.Down("ws03") {
		t.Fatal("failed entry marked usable")
	}
	got := orcaStatus(t, &r, OrcaRuntimeInput{})
	if !slices.Equal(got.Running, []string{"ws01"}) || !slices.Equal(got.Stale, []string{"ws01"}) {
		t.Fatal(got)
	}
	_, err = r.Apply("restart-stale", OrcaRuntimeInput{}, orcaRecords())
	must(t, err)
	if r.Down("ws01") || !r.Down("ws02") {
		t.Fatal("restarted the wrong service")
	}
	r.Forget("ws02")
	if r.Down("ws02") {
		t.Fatal("new allocation inherited a failure")
	}
}

func TestOrcaRuntimeUnknownAndMissingUnit(t *testing.T) {
	for _, flag := range []string{"templateMissing", "unitConflict", "unitWriteFailed", "reloadFailed", "startFailed"} {
		var r OrcaRuntime
		q := orcaFixture()
		if err := json.Unmarshal([]byte(`{"`+flag+`":true}`), &q); err != nil {
			t.Fatal(err)
		}
		_, err := r.Apply("update", q, orcaRecords())
		var e *SetupError
		if !errors.As(err, &e) || e.Code != 6 {
			t.Fatal(err)
		}
		if view := orcaStatus(t, &r, OrcaRuntimeInput{}); view.Job == nil || view.Job.State != "failed" {
			t.Fatal(view)
		}
	}
}
