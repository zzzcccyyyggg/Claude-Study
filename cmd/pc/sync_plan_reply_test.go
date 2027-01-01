package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/vmproto"
)

type syncPlanTrace struct {
	operations   []string
	offsets      []int64
	tx, previous string
	output       string
	err          error
}

// Record every write, even if a malformed plan mistakenly requests a file.
// A synthetic deduplication grant keeps accidental uploads off data lanes.
func runPlanReplies(t *testing.T, root string, store syncStorage, pages []string, abortErr error, dry bool) syncPlanTrace {
	t.Helper()
	var trace syncPlanTrace
	args := []string{root}
	if dry {
		args = append([]string{"--试运行"}, args...)
	}
	trace.output, trace.err = runSyncControlAt(t, args, func(m proto.Msg) (any, error) {
		var q vmproto.ProjectSyncRequest
		if m.Decode(&q) != nil || q.Project != "demo" || len(q.ID) != 32 {
			return nil, errors.New("invalid transaction")
		}
		if m.T == "sync.put" {
			trace.operations = append(trace.operations, m.T)
			return syncPutReply{Same: true}, nil
		}
		if m.T != "sync.project" || q.Validate() != nil {
			return nil, errors.New("invalid project operation")
		}
		trace.operations = append(trace.operations, q.Op)
		if q.Op == "abort" && trace.tx == "" {
			trace.previous = q.ID
			return nil, &remoteError{Code: "sync_expired"}
		}
		if q.Op == "begin" {
			trace.tx = q.ID
		}
		if q.ID != trace.tx {
			return nil, errors.New("changed transaction")
		}
		switch q.Op {
		case "plan":
			index := len(trace.offsets)
			trace.offsets = append(trace.offsets, q.Offset)
			if index >= len(pages) {
				return nil, errors.New("unexpected extra page")
			}
			return json.RawMessage(pages[index]), nil
		case "abort":
			if abortErr != nil {
				return nil, abortErr
			}
		case "commit":
			return vmproto.ProjectSyncResult{Done: true}, nil
		}
		return struct{}{}, nil
	}, nil, store)
	return trace
}

func TestSyncPlanReplyRejectsMalformedPages(t *testing.T) {
	small := digestBytes([]byte("synthetic"))
	large := bytes.Repeat([]byte("x"), vmproto.MaxSyncInline+1)
	needs := fmt.Sprintf(`{"items":[{"kind":"need","value":"%s"},{"kind":"need","value":"%s"}],"next":2}`, small, digestBytes(large))
	for _, tc := range []struct {
		name  string
		pages []string
		dry   bool
	}{
		{"null items", []string{`{"items":null,"done":true}`}, false},
		{"null next", []string{`{"next":null,"done":true}`}, false},
		{"null items and next", []string{`{"items":null,"next":null,"done":true}`}, false},
		{"dry run", []string{`{"items":null,"done":true}`}, true},
		{"null done", []string{strings.TrimSuffix(needs, "}") + `,"done":null}`, `{"next":2,"done":true}`}, false},
		{"invalid last page", []string{needs, `{"items":null,"next":2,"done":true}`}, false},
		{"missing next after offset", []string{needs, `{"done":true}`}, false},
		{"wrong cursor", []string{needs, `{"next":1,"done":true}`}, false},
		{"no progress", []string{needs, `{"next":2,"done":false}`}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, store := syncAdmissionSource(t)
			syncTestFile(t, root, "large", large)
			got := runPlanReplies(t, root, store, tc.pages, nil, tc.dry)
			wantOps := "begin manifest plan abort"
			wantOffsets := []int64{0}
			if tc.pages[0] == needs {
				wantOps = "begin manifest plan plan abort"
				wantOffsets = append(wantOffsets, 2)
			}
			if pcExitCode(got.err) != 1 || got.output != "" || strings.Join(got.operations, " ") != wantOps || !slices.Equal(got.offsets, wantOffsets) {
				t.Fatalf("invalid plan allowed: ops=%v offsets=%v exit=%d err=%v", got.operations, got.offsets, pcExitCode(got.err), got.err)
			}
			if saved, err := os.ReadFile(store.txPath("demo")); err != nil || len(saved) != 0 {
				t.Fatal("confirmed abort did not clear session", err)
			}
		})
	}
}

func TestSyncPlanReplyAcceptsOmissions(t *testing.T) {
	need := fmt.Sprintf(`{"items":[{"kind":"need","value":"%s"}],"next":1}`, digestBytes([]byte("synthetic")))
	for _, tc := range []struct {
		name    string
		pages   []string
		ops     string
		offsets []int64
	}{
		{"empty final", []string{`{"done":true}`}, "begin manifest plan commit", []int64{0}},
		{"explicit empty", []string{`{"items":[],"next":0,"done":true}`}, "begin manifest plan commit", []int64{0}},
		{"nonfinal omits done", []string{need, `{"next":1,"done":true}`}, "begin manifest plan plan blob commit", []int64{0, 1}},
		{"backup and delete", []string{`{"items":[{"kind":"backup","value":"same"},{"kind":"delete","value":"same"}],"next":2,"done":true}`}, "begin manifest plan commit", []int64{0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, store := syncAdmissionSource(t)
			got := runPlanReplies(t, root, store, tc.pages, nil, false)
			if got.err != nil || got.output == "" || strings.Join(got.operations, " ") != tc.ops || !slices.Equal(got.offsets, tc.offsets) {
				t.Fatal(got.operations, got.offsets, got.err)
			}
			if saved, err := os.ReadFile(store.txPath("demo")); err != nil || len(saved) != 0 {
				t.Fatal("commit left session", err)
			}
		})
	}
}

func TestSyncPlanReplyRetainsUnconfirmedAbort(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
	}{
		{"lost", io.EOF}, {"denied", &remoteError{Code: "denied"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, store := syncAdmissionSource(t)
			bad := runPlanReplies(t, root, store, []string{`{"next":null,"done":true}`}, tc.cause, false)
			saved, err := os.ReadFile(store.txPath("demo"))
			if err != nil || pcExitCode(bad.err) != 1 || string(saved) != bad.tx || len(saved) != 32 || strings.Join(bad.operations, " ") != "begin manifest plan abort" {
				t.Fatal("lost session after unconfirmed abort", bad.operations, bad.err, err)
			}
			next := runPlanReplies(t, root, store, []string{`{"done":true}`}, nil, false)
			if next.err != nil || next.previous != bad.tx || next.tx == bad.tx || strings.Join(next.operations, " ") != "abort begin manifest plan commit" {
				t.Fatal("wrong cleanup on rerun", next.operations, next.err)
			}
			if saved, err := os.ReadFile(store.txPath("demo")); err != nil || len(saved) != 0 {
				t.Fatal("unresolved session after recovery", err)
			}
		})
	}
}

// The first 22 cases exercise the same predicate as the archived pc
// send_project pagination loop, independently of the transaction fixture.
func TestSyncPlanReplyPageShape(t *testing.T) {
	const item = `{"kind":"delete","value":"gone"}`
	full := strings.Repeat(item+",", vmproto.MaxSyncPage-1) + item
	for _, tc := range []struct {
		name   string
		offset int64
		body   string
		valid  bool
	}{
		{"empty final", 0, `{"done":true}`, true},
		{"explicit empty", 0, `{"done":true,"next":0,"items":[]}`, true},
		{"nonfinal omits done", 0, `{"items":[` + item + `],"next":1}`, true},
		{"nonzero empty final", 1, `{"next":1,"done":true}`, true},
		{"null items", 0, `{"items":null,"done":true}`, false},
		{"null next", 0, `{"next":null,"done":true}`, false},
		{"null next and items", 0, `{"next":null,"items":null,"done":true}`, false},
		{"null done", 0, `{"items":[` + item + `],"next":1,"done":null}`, false},
		{"null items after need", 2, `{"items":null,"next":2,"done":true}`, false},
		{"empty object", 0, `{}`, false},
		{"wrong items", 0, `{"items":{},"done":true}`, false},
		{"bool cursor", 0, `{"next":false,"done":true}`, false},
		{"float cursor", 0, `{"next":0.0,"done":true}`, false},
		{"string cursor", 0, `{"next":"0","done":true}`, false},
		{"missing next", 2, `{"done":true}`, false},
		{"different offset", 2, `{"next":1,"done":true}`, false},
		{"no progress", 2, `{"next":2}`, false},
		{"oversized page", 0, `{"items":[` + full + "," + item + `],"next":25}`, false},
		{"max cursor", 599999, `{"items":[` + item + `],"next":600000,"done":true}`, true},
		{"cursor too high", 600000, `{"items":[` + item + `],"next":600001,"done":true}`, false},
		{"numeric done", 0, `{"done":1}`, false},
		{"string done", 0, `{"done":"true"}`, false},
		{"full page", 0, `{"items":[` + full + `],"next":24}`, true},
		{"complete result", 0, `{"done":true,"size":0,"backup_dir":""}`, true},
		{"negative offset", -1, `{"items":[` + item + `],"next":0,"done":true}`, false},
		{"wrong case", 0, `{"Done":true}`, false},
		{"duplicate next", 0, `{"done":true,"next":1,"next":0}`, false},
		{"duplicate items", 0, `{"items":null,"items":[],"done":true}`, false},
		{"duplicate done", 0, `{"done":false,"done":true}`, false},
		{"null page", 0, `null`, false},
		{"array page", 0, `[]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := decodeSyncPlanReply([]byte(tc.body), tc.offset)
			if (err == nil) != tc.valid || !tc.valid && !errors.Is(err, errSyncPlanPage) {
				t.Fatal(page, err)
			}
			if tc.valid && (page.Next != tc.offset+int64(len(page.Items)) || page.Done != strings.Contains(tc.body, `"done":true`)) {
				t.Fatal("decoded cursor", page)
			}
		})
	}
}

func TestSyncPlanReplyInvalidItem(t *testing.T) {
	for name, bad := range map[string]string{
		"null":             `null`,
		"array":            `["delete","gone"]`,
		"missing kind":     `{"value":"x"}`,
		"null kind":        `{"kind":null,"value":"x"}`,
		"null value":       `{"kind":"delete","value":null}`,
		"non-string value": `{"kind":"delete","value":2}`,
		"duplicate value":  `{"kind":"delete","value":"a","value":"b"}`,
		"case alias":       `{"kind":"delete","Value":"file"}`,
	} {
		t.Run(name, func(t *testing.T) {
			body := `{"next":2,"done":true,"items":[{"kind":"backup","value":"ok"},` + bad + `]}`
			page, err := decodeSyncPlanReply([]byte(body), 0)
			if err == nil || len(page.Items) != 0 || page.Done || page.Next != 0 {
				t.Fatal("malformed item exposed a partial page", page, err)
			}
		})
	}
}
