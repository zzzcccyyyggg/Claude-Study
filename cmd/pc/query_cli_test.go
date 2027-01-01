package main

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
)

func TestPCEntryRejectsBeforeDial(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("PC_STATION", "")
	denyDial := func(string) (*client, error) {
		t.Fatal("invalid input reached the gateway")
		return nil, nil
	}
	for _, args := range [][]string{
		{"--站", "02", "status"}, {"--站", "+2", "status"}, {"用", "02"},
		{"status", "--json", "extra"}, {"jobs", "extra"}, {"站", "extra"},
		{"未知\n命令\u202e"},
	} {
		err := runWithDial(args, denyDial)
		if pcExitCode(err) != 2 || strings.ContainsAny(err.Error(), "\n\u202e") {
			t.Errorf("args=%q, error=%v", args, err)
		}
	}
	if _, err := os.Stat(statePath()); !os.IsNotExist(err) {
		t.Fatalf("usage errors wrote station state: %v", err)
	}
}

func TestPCStatusQuality(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 30, 0, 0, time.UTC)
	s := proto.PcStatus{
		RTTms: 15, Since: "2026-12-22T08:30:00.123Z",
		LastXfer: &proto.XferStat{Kind: "put", Bytes: 1 << 20, Ms: 2000, At: "2026-12-24T16:25:00+08:00"},
	}
	want := []string{
		"  连接：往返 15 毫秒，这次连上 2 天 2 小时",
		"  最近一次大文件：放到电脑上 1.0 MB，512.0 KB/秒（2 小时 5 分钟前）",
	}
	if got := statusQuality(s, now); !reflect.DeepEqual(got, want) {
		t.Fatalf("quality lines = %q, want %q", got, want)
	}
	s = proto.PcStatus{Since: "invalid", LastXfer: &proto.XferStat{Kind: "put", Bytes: 1, Ms: 0}}
	if got := statusQuality(s, now); len(got) != 0 {
		t.Fatalf("unexpected quality lines = %q", got)
	}
}

func TestPCJobLineAndFixedTaskBounds(t *testing.T) {
	job := proto.ActiveJob{ID: "job_1", Task: "自检", State: "running"}
	if line, err := jobLine(job, "进度\n", "一\u2066二"); err != nil || line != "job_1  自检  运行中  进度?  一?二" {
		t.Fatalf("job line = %q, %v", line, err)
	}
	for _, id := range []string{"", "路径", "a b", "id\n", strings.Repeat("a", 65)} {
		job.ID = id
		if _, err := jobLine(job, "", ""); err == nil {
			t.Errorf("invalid job ID accepted: %q", id)
		}
	}
	if _, _, err := parseFixedRunArgs([]string{"ZIP打包", "素材/A.txt", "素材/a.txt"}); err == nil {
		t.Fatal("duplicate input accepted")
	}
}

func TestPCResultCodes(t *testing.T) {
	if got := pcExitCode(&remoteError{Code: "busy", Msg: "用法提示"}); got != 1 {
		t.Fatalf("busy message changed remote status to %d", got)
	}
	if got := pcExitCode(&remoteError{Code: "offline", Msg: "离线"}); got != 3 {
		t.Fatalf("offline exit = %d", got)
	}
	if got := pcExitCode(reportedExit(2)); got != 2 {
		t.Fatalf("already reported usage exit = %d", got)
	}
}
