package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"wscompute/proto"
	"wscompute/vmproto"
)

func TestAssistantNativeJobMessages(t *testing.T) {
	f := vmRouteFlow(t, true)
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	first := assistantVMSent(f, "first", "主控", "one", 0)
	other := assistantVMSent(f, "other", "乙方", "two", 0)
	readList := func(turn row) row {
		t.Helper()
		return f.send(pcObservation(turn, "--站", "2", "toolchain", "list"), "pc-toolchain")
	}
	a, b := readList(first), readList(other)
	s := f.z.slots[2]
	list := func(turn, receipt row) {
		t.Helper()
		before := s.seq
		got := f.send(pcObservation(turn, "--站", "2", "jobs"), "jobs")
		want := []proto.ActiveJob{{ID: receipt["job"].(string), Task: pcToolTask, State: "done"}}
		text := fmt.Sprintf("%s  虚拟机工具链  已完成  退出码 0，用时 %d 毫秒", receipt["job"], receipt["duration_ms"])
		if s.seq != before || got["stdout"] != text || got["exit_code"] != 0 || !reflect.DeepEqual(got["jobs"], want) {
			t.Fatalf("jobs=%v want=%q", got, text)
		}
	}
	list(first, a)
	list(other, b)
	f.reject(pcObservation(first, "wait", b["job"].(string)))
	f.reject(pcObservation(other, "wait", a["job"].(string)))
	public := f.send(zoneInput{Op: "jobs", Slot: 2}, "jobs")
	if public["stdout"] != nil || len(public["jobs"].([]proto.ActiveJob)) != 0 {
		t.Fatal(public)
	}
	// Simulate an older three-field receipt. A completed state cannot tell
	// us its duration, and jobs must not force a read to fill in the gap.
	if len(s.toolJobs) != 2 || s.toolJobs[0].job.ID != a["job"] {
		t.Fatal(s.toolJobs)
	}
	s.toolJobs[0].message = ""
	before := s.seq
	short := f.send(pcObservation(first, "--站", "2", "jobs"), "jobs")
	if s.seq != before || short["stdout"] != a["job"].(string)+"  虚拟机工具链  已完成" {
		t.Fatal(short)
	}
	list(other, b)
	// Re-reading the same exit by its original slot does not submit anything
	// or add another row. Only that assistant sees the terminal text.
	again := f.send(pcObservation(first, "wait", a["job"].(string)), "pc-tool-wait")
	if again["slot"] != 2 || !reflect.DeepEqual(again["requests"], []string{"exec.read"}) {
		t.Fatal(again)
	}
	list(first, a)
	list(other, b)
}

func TestAssistantNativeExitEvidence(t *testing.T) {
	const success = `{"id":"vm-test","code":0,"durationMs":0}`
	for _, tc := range []struct {
		name, exit, text, want string
	}{
		{"verified", success, "fixture", "退出码 0，用时 0 毫秒"},
		{"workerCode", `{"id":"vm-test","code":23,"durationMs":71}`, "hidden", "退出码 23，用时 71 毫秒"},
		{"timeout", `{"id":"vm-test","code":-1,"durationMs":1100,"timedOut":true}`, "hidden", "运行超时，退出码 -1，用时 1100 毫秒"},
		{"cancelFirst", `{"id":"vm-test","code":0,"durationMs":3,"timedOut":true,"cancelled":true}`, "hidden", "已取消，退出码 0，用时 3 毫秒"},
		{"wrongDirectory", success, "other", ""},
		{"wrongID", `{"id":"vm-other","code":0,"durationMs":0}`, "fixture", ""},
		{"noDuration", `{"id":"vm-test","code":0}`, "fixture", ""},
		{"noCode", `{"id":"vm-test","durationMs":2}`, "fixture", ""},
		{"missingExit", "null", "fixture", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := pcToolReceipt{turn: "turn", job: proto.ActiveJob{ID: "vm-test", Task: pcExecTask, State: "running"},
				check: pcCheckResult{verify: true, stdout: pcSyncDir, privateDir: "fixture"}}
			count := 0
			read := func(q vmproto.ExecRead, page *pcReadOutput) error {
				count++
				if q.ID != r.job.ID || r.message != "" {
					t.Fatal(q.ID, r.message)
				}
				end := int64(len(tc.text))
				page.Offset, page.Next = &q.Offset, &end
				if q.Offset == 0 {
					page.Data = []byte(tc.text)
					return nil
				}
				page.Done = true
				return json.Unmarshal([]byte(tc.exit), &page.Exit)
			}
			if got, err := r.readOutput(&zoneTurn{id: "other"}, 1, "pc-tool-wait", new(labTask), read); err == nil || got != nil || count != 0 {
				t.Fatal("cross-turn read", got, err)
			}
			owner := &zoneTurn{id: "turn", work: "w"}
			got, err := r.readOutput(owner, 1, "pc-tool-wait", new(labTask), read)
			if count != 2 || r.message != tc.want {
				t.Fatal(count, r.message, err)
			}
			if tc.want == "" {
				if err == nil || got != nil {
					t.Fatal("accepted incomplete or mismatched output", got, err)
				}
				return
			}
			want := ""
			if tc.name == "verified" {
				want = pcSyncDir
			}
			if err != nil || got["stdout"] != want || got["action"] != "completed" {
				t.Fatal(got, err)
			}
			// An interrupted second wait does not replace an earlier receipt.
			if _, err = r.readOutput(owner, 1, "pc-tool-wait", new(labTask), func(vmproto.ExecRead, *pcReadOutput) error { return errNoTurn }); err == nil || r.message != tc.want {
				t.Fatal(err, r.message)
			}
		})
	}
}
