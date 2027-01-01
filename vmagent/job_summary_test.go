package vmagent

import (
	"encoding/json"
	"reflect"
	"testing"

	"wscompute/proto"
	"wscompute/station"
)

func TestFixedJobSummaries(t *testing.T) {
	// Deliberately populate every result field, including unrelated ones.
	// The list is a field projection, not a trimmed copy of the result.
	private := "not part of the list"
	result := station.TaskResult{
		Checksum: &station.ArchiveDigest{SHA256: private}, Unpacked: &station.UnpackedArchive{Path: private},
		Loudness: &station.LoudnessResult{}, CSV: &station.CSVOverview{Columns: []string{private}},
		Stats: &station.CSVStats{}, Query: &station.CSVQuery{Preview: [][]*string{{&private}}},
		Video: &station.VideoInfo{}, Frame: &station.VideoFrame{Path: private},
		Output: &station.OutputFile{Path: private}, Script: &station.ScriptResult{Stdout: private, Stderr: private},
	}
	q := &FixedJobs{rows: []*taskRow{
		{info: station.JobInfo{ID: "a", Task: "受控程序", State: "done", Message: "已完成", TaskResult: result}, batch: &scriptBatch{}},
		{info: station.JobInfo{ID: "b", Task: "ZIP打包", State: "cancelling", Step: "处理中"}},
		{info: station.JobInfo{ID: "c", Task: "自检", State: "queued"}},
	}}
	check := func(want []map[string]string) {
		t.Helper()
		m, err := proto.NewMsg("reply", 1, station.JobsReply{Jobs: q.Summaries()})
		var got struct{ Jobs []map[string]string }
		if err != nil || m.Decode(&got) != nil || !reflect.DeepEqual(got.Jobs, want) {
			t.Fatalf("jobs=%s want=%v, err=%v", m.Body, want, err)
		}
	}
	a := map[string]string{"id": "a", "task": "受控程序", "state": "done", "message": "已完成"}
	b := map[string]string{"id": "b", "task": "ZIP打包", "state": "cancelling", "step": "处理中"}
	c := map[string]string{"id": "c", "task": "自检", "state": "queued"}
	check([]map[string]string{c, b, a})
	if got, err := json.Marshal(q.List(true)); err != nil || string(got) != `[{"id":"b","task":"ZIP打包","state":"cancelling"}]` {
		t.Fatalf("workload=%s, err=%v", got, err)
	}
	if q.rows[0].info.Script.Stdout != private || q.rows[0].info.Output.Path != private {
		t.Fatal("listing changed wait results")
	}
	q.denyScript = true
	check([]map[string]string{c, b})
	q.denyScript, q.denyTask = false, true
	check([]map[string]string{a})
	q.denyScript = true
	check([]map[string]string{})
}
