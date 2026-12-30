package station

import (
	"math"
	"strings"
	"testing"
)

func TestLiteralScriptRejectsInvalidReply(t *testing.T) {
	good := func() JobInfo {
		return JobInfo{ID: strings.Repeat("a", 26), Task: "受控程序", State: "done",
			TaskResult: TaskResult{Script: &ScriptResult{Stdout: "结果\n"}}}
	}
	if err := ValidateLiteralJob(good()); err != nil {
		t.Fatal(err)
	}
	for i, change := range []func(*JobInfo){
		func(x *JobInfo) { x.Task = "自检" },
		func(x *JobInfo) { x.ID = "vm-" + x.ID },
		func(x *JobInfo) { x.State = "cancelled" },
		func(x *JobInfo) { x.State = "failed" },
		func(x *JobInfo) { x.State = "running" },
		func(x *JobInfo) { x.Message = "伪造" },
		func(x *JobInfo) { x.Step = "处理中" },
		func(x *JobInfo) { x.Script = nil },
		func(x *JobInfo) { x.Output = &OutputFile{Path: "成果/文件"} },
		func(x *JobInfo) { x.Checksum = &ArchiveDigest{} },
		func(x *JobInfo) { x.Script.Exit = -1 },
		func(x *JobInfo) { x.Script.Exit = 1; x.Script.Error = LiteralUnsupported },
		func(x *JobInfo) { x.Script.Stdout = "缺少换行" },
		func(x *JobInfo) { x.Script.Stdout = strings.Repeat("a", 64<<10) + "\n" },
		func(x *JobInfo) { x.Script.Stdout = "\xff\n" },
		func(x *JobInfo) { x.Script.Truncated = true },
		func(x *JobInfo) { x.Script.Written = 1 },
		func(x *JobInfo) { x.Script.Error = "unexpected" },
		func(x *JobInfo) { x.Script.Stderr = "unexpected" },
		func(x *JobInfo) { x.Script.Seconds = math.NaN() },
		func(x *JobInfo) { x.Script.Seconds = math.Inf(1) },
		func(x *JobInfo) { x.Script.Seconds = -1 },
	} {
		job := good()
		change(&job)
		if ValidateLiteralJob(job) == nil {
			t.Fatalf("accepted bad reply %d", i)
		}
	}
}
