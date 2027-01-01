package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"wscompute/proto"
)

func execReceipt(text string) proto.Msg {
	return pcReply("reply", strings.ReplaceAll(text, "$JOB", testSafeVMJobID))
}

func TestSafeExecRequiresUnambiguousJob(t *testing.T) {
	for _, body := range []string{
		`{"id":"$JOB","state":"running"}`,
		`{"id":"$JOB","state":"unknown","task":"虚拟机命令"}`,
		`{"id":"$JOB","state":"done","task":"自检"}`,
		`{"id":"$JOB","ID":"$JOB","state":"running","task":"虚拟机命令"}`,
		`{"id":"$JOB","state":"failed","state":"running","task":"虚拟机命令"}`,
		`{"id":"vm-test","state":"running","task":"虚拟机命令"}`,
	} {
		f := pcFixture{t: t, replies: []proto.Msg{execReceipt(body)}}
		c, _ := f.dial(defaultGate)
		out, err := capturePCStdout(t, func() error { return runSafeExec(c, []string{"--", "true"}, true) })
		c.close()
		calls := f.verify()
		if err == nil || out != "" || len(calls) != 1 || calls[0]["t"] != "exec" {
			t.Fatalf("ambiguous task %s returned: %v %q", body, err, out)
		}
	}
}

func TestSafeExecRejectsIncompleteExitAndOutput(t *testing.T) {
	good := `{"id":"$JOB","code":0,"durationMs":4}`
	payload := `{"offset":0,"next":1,"data":"eA==","done":true,"exit":`
	for _, body := range []string{
		payload + `{"id":"$JOB","durationMs":1}}`,
		payload + `{"id":"$JOB","code":0}}`,
		payload + `{"id":"$JOB","code":null,"durationMs":1}}`,
		payload + `{"id":"$JOB","code":0,"durationMs":-1}}`,
		payload + `{"id":"$JOB","code":256,"durationMs":1}}`,
		payload + `{"id":"$JOB","code":-2,"durationMs":1}}`,
		payload + `{"id":"$JOB","code":1,"code":0,"durationMs":1}}`,
		payload + `{"id":"$JOB","code":0,"durationMs":1,"timedOut":1}}`,
		payload + `{"id":"$JOB","code":0,"durationMs":1,"cancelled":null}}`,
		payload + `{"id":"vm-wrong","code":0,"durationMs":1}}`,
		`{"offset":0,"next":1,"data":"eA==","done":true}`,
		`{"offset":0,"next":0,"exit":` + good + `}`,
		`{"offset":0,"next":1,"done":true,"exit":` + good + `}`,
		`{"offset":0,"next":1,"data":"eA==","DONE":true,"exit":` + good + `}`,
		`{"offset":1,"next":1,"done":true,"exit":` + good + `}`,
		`{"next":0,"done":true,"exit":` + good + `}`,
		`{"offset":0,"done":true,"exit":` + good + `}`,
		`{"offset":0,"next":0,"done":true,"done":false,"exit":` + good + `}`,
	} {
		f := pcFixture{t: t, replies: []proto.Msg{execReceipt(body)}}
		c, _ := f.dial(defaultGate)
		out, err := capturePCStdout(t, func() error { return waitSafeExec(c, testSafeVMJobID, false) })
		c.close()
		calls := f.verify()
		if err == nil || out != "" || len(calls) != 1 || calls[0]["t"] != "exec.read" {
			t.Fatalf("bad receipt %s accepted: %v %q", body, err, out)
		}
	}
}

func TestSafeExecFailureIsNotSuccessWithJSON(t *testing.T) {
	for _, tc := range []struct {
		code             int
		flags, state     string
		timed, cancelled bool
	}{
		{0, "", "done", false, false},
		{0, `,"cancelled":true`, "cancelled", false, true},
		{0, `,"timedOut":true`, "failed", true, false},
		{0, `,"timedOut":true,"cancelled":true`, "failed", true, true},
		{1, "", "failed", false, false},
	} {
		exit := `{"id":"$JOB","durationMs":5,"code":` + strconv.Itoa(tc.code) + tc.flags + `}`
		for _, useJSON := range []bool{false, true} {
			f := pcFixture{t: t, replies: []proto.Msg{
				execReceipt(`{"offset":0,"next":1,"data":"5A=="}`),
				execReceipt(`{"offset":1,"next":7,"data":"uK0JGwoA","done":true,"exit":` + exit + `}`),
			}}
			c, _ := f.dial(defaultGate)
			out, err := capturePCStdout(t, func() error { return waitSafeExec(c, testSafeVMJobID, useJSON) })
			c.close()
			f.verify()
			want := 0
			if tc.state != "done" {
				want = 1
			}
			if pcExitCode(err) != want {
				t.Fatalf("status %v with %+v", err, tc)
			}
			if useJSON {
				var row safeExecReport
				if json.Unmarshal([]byte(out), &row) != nil || row.ID != testSafeVMJobID || row.Task != "虚拟机命令" ||
					row.State != tc.state || row.Code != tc.code || row.Cancelled != tc.cancelled || row.TimedOut != tc.timed || row.DurationMs != 5 {
					t.Fatalf("JSON reply %s with %+v", out, tc)
				}
				out = row.Stdout
			}
			if out != "中    ?\n?" {
				t.Fatalf("output %q", out)
			}
		}
	}
}
