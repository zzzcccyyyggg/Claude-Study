package main

import (
	"strings"
	"testing"
	"wscompute/station"
)

// Relative to the client-visible station root. Each directory fits the
// per-name limit. Only the total size of an unpacked member is at issue.
func stagedArchiveFixture(n int) string {
	prefix := "素材/" + strings.Repeat(strings.Repeat("样", 76)+"/", 4)
	return prefix + strings.Repeat("a", n-len(prefix)-len(".txt")) + ".txt"
}

func TestPCArchiveMemberBudget(t *testing.T) {
	a, b := stagedArchiveFixture(981), stagedArchiveFixture(982)
	const other = "项目/说明.txt"
	deep := "素材/" + strings.Repeat("d/", 28) + "甲.txt"
	stage := &pcStage{request: "doc", prefix: batchDir(1), entries: map[string]pcStagedFile{}}
	for _, p := range []string{a, b, other, deep, "素材/c.txt"} {
		if !pcPutLocation(p) {
			t.Fatal("unreachable input", len(p))
		}
		if err := (station.TaskRequest{Task: "ZIP打包", Args: []string{stage.prefix + p}}).Validate(); err != nil {
			t.Fatal("ordinary staged path must fit", err)
		}
		stage.entries[p] = pcStagedFile{}
	}
	slot := &localSlot{stages: []*pcStage{stage}}
	for _, tc := range []struct {
		title string
		src   []string
		valid bool
	}{
		{"byte ceiling", []string{a, other}, true},
		{"one extra byte", []string{b, other}, false},
		{"reversed", []string{other, b}, false},
		{"common root removed", []string{b, "素材/c.txt"}, true},
		{"same directory", []string{b, a}, true},
		{"no parent retained", []string{b}, true},
		{"30 levels", []string{deep, other}, true},
	} {
		t.Run(tc.title, func(t *testing.T) {
			n, err := slot.pcPlan("doc", "ZIP打包", tc.src)
			if (err == nil) != tc.valid || tc.valid && n != len(tc.src) {
				t.Fatalf("plan count=%d error=%v, want valid=%v", n, err, tc.valid)
			}
			_, _, err = stage.task("ZIP打包", tc.src, nil)
			if (err == nil) != tc.valid {
				t.Fatalf("submit %v, want valid=%v", err, tc.valid)
			}
			if stage.job != "" || len(stage.entries) != 5 {
				t.Fatal("preflight modified stage")
			}
		})
	}
}

func TestPCArchiveRetryAfterOverlongMember(t *testing.T) {
	f := deferredFlow(t)
	a, b := labFile{Name: "a.txt", Data: []byte("one")}, labFile{Name: "b.txt", Data: []byte("two")}
	sent := assistantPutTurn(f, "claude", a, b)
	const other = "项目/说明.txt"
	large, smaller := stagedArchiveFixture(982), stagedArchiveFixture(981)
	assistantPut(f, sent, 2, []string{large}, []int64{3}, nativeInput+a.Name, large)
	assistantPut(f, sent, 2, []string{other}, []int64{3}, nativeInput+b.Name, other)
	before := len(f.z.history.Events)
	f.reject(pcObservation(sent, "--站", "2", "run", "ZIP打包", large, other, "--bg"))
	if len(f.z.history.Events) != before {
		t.Fatal("archive layout rejection consumed the pending request")
	}
	assistantPut(f, sent, 2, []string{smaller}, []int64{3}, nativeInput+a.Name, smaller)
	got := f.send(pcObservation(sent, "--站", "2", "run", "ZIP打包", smaller, other), "completed")
	if got["slot"] != 2 {
		t.Fatal("wrong slot", got["slot"])
	}
	job := got["job"].(string)
	f.restart()
	if len(f.z.slots) != 0 {
		t.Fatal("restoring the result re-ran a station")
	}
	assistantPutClaim(f, sent, job, labFile{Name: smaller, Data: a.Data}, labFile{Name: other, Data: b.Data})
}
