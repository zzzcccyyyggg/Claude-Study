package station

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestDesktopWireFields(t *testing.T) {
	raw := []byte(`{"tiers":["native"],"paused":true,"disconnected":true,"update_disabled":true,"vm_web_sharing":true,"allow_task_sleep":true,"max_jobs":3,"cpu_percent":55,"memory_mb":3072,"folder_gb":20}`)
	var s Settings
	if json.Unmarshal(raw, &s) != nil {
		t.Fatal("settings decoder")
	}
	if b, err := json.Marshal(s); err != nil || string(b) != string(raw) {
		t.Fatal(string(b), err)
	}
	var st Status
	raw = []byte(`{"paired":true,"online":true,"account":"test","allowed":["script"],"mine":[],"effective":[],"paused":true,"problem":"sample","since":"2024-06-30T10:30:12Z"}`)
	if json.Unmarshal(raw, &st) != nil {
		t.Fatal("status decoder")
	}
	if b, err := json.Marshal(st); err != nil || string(b) != string(raw) {
		t.Fatal(string(b), err)
	}
}

func TestSettingsLimits(t *testing.T) {
	for i, c := range []struct {
		in        Settings
		mb, cores int
		want      [4]int
	}{
		{Settings{}, 0, 0, [4]int{4, 50, 2048, 100}},
		{Settings{}, 16383, 8, [4]int{4, 50, 7680, 100}},
		{Settings{MemoryMB: 99999, MaxJobs: 40, CPUPercent: 110, FolderGB: 100001}, 8390, 20, [4]int{16, 100, 6144, 100000}},
		{Settings{MaxJobs: 8, CPUPercent: 1, FolderGB: -1}, 1024, 2, [4]int{4, 10, 512, 1}},
		{Settings{MaxJobs: -1, MemoryMB: 111}, 8192, 8, [4]int{1, 50, 512, 100}},
		{Settings{MaxJobs: 16, MemoryMB: 90000}, 0, 0, [4]int{16, 50, 65536, 100}},
		{Settings{MaxJobs: 15, MemoryMB: 3123}, 8192, 6, [4]int{6, 50, 3123, 100}},
	} {
		s := c.in.Limits(c.mb, c.cores)
		if got := [4]int{s.MaxJobs, s.CPUPercent, s.MemoryMB, s.FolderGB}; got != c.want {
			t.Errorf("%d got %v want %v", i, got, c.want)
		}
		if !reflect.DeepEqual(s, s.Limits(c.mb, c.cores)) {
			t.Fatal("non-idempotent limits")
		}
	}
}
func TestReservedMemory(t *testing.T) {
	s := Settings{MaxJobs: 4, MemoryMB: 4096}
	for _, c := range []struct {
		reserve, cap int
		want         Budget
	}{
		{0, 0, Budget{4, 12, 1024}}, {2048, 320, Budget{4, 12, 320}},
		{3584, 0, Budget{4, 12, 128}}, {3585, 0, Budget{0, 12, 127}}, {5000, 0, Budget{0, 12, 0}},
	} {
		if got := s.TaskBudget(8192, 8, c.reserve, c.cap); got != c.want {
			t.Error(c, got)
		}
	}
	if (Settings{MaxJobs: 16, CPUPercent: 10}).TaskBudget(8192, 16, 0, 0).PerTaskCPUPercent != 1 {
		t.Error("minimum CPU")
	}
}
func TestIdleTime(t *testing.T) {
	zero, halfHour := 0, 30
	if IdleDuration(nil) != 10*time.Minute || IdleDuration(&zero) != 0 || IdleDuration(&halfHour) != 30*time.Minute {
		t.Fatal("idle preference")
	}
}

func TestDesktopHeadline(t *testing.T) {
	now := time.Unix(10000, 0)
	st := Status{}
	s := Settings{Disconnected: true, Paused: true}
	check := func(sw, active bool, want string) {
		t.Helper()
		if got := st.Headline(s, sw, active, now); got != want {
			t.Errorf("%q want %q", got, want)
		}
	}
	check(true, true, "正在连接新的服务器…")
	check(false, true, "已断开")
	s.Disconnected = false
	check(false, false, "还没有连接服务器")
	st.Paired = true
	check(false, false, "正在连接…")
	st.Problem = "test"
	check(false, false, "没有连上服务器")
	st.Online = true
	check(false, true, "已暂停")
	s.Paused = false
	check(false, true, "正在为隔离区干活")
	st.Since = now.Add(-4999 * time.Millisecond)
	check(false, false, "刚连上，正在确认…")
	st.Since = now.Add(-5 * time.Second)
	check(false, false, "已连上，但没有可以做的事")
	st.Effective = []string{"native"}
	check(false, false, "已连上，随时可以干活")
}
func TestNativeCommandStart(t *testing.T) {
	var c NativeCommand
	if err := json.Unmarshal([]byte(`{"argv":["pwd"],"env":["A=b"],"timeoutSec":8,"bg":true}`), &c); err != nil {
		t.Fatal(err)
	}
	q, err := c.Start("vm-1")
	if err != nil || q.Dir != "" || !q.Bg || q.TimeoutSec != 8 || q.Argv[0] != "pwd" || q.Env[0] != "A=b" {
		t.Fatal(q, err)
	}
	c.Project = "中文项目"
	if q, err = c.Start("vm-2"); err != nil || q.Dir != "/home/dev/项目/中文项目" {
		t.Fatal(q, err)
	}
	c.Project = "../outside"
	if _, err = c.Start("vm-3"); err == nil {
		t.Fatal("invalid project")
	}
	c.Project = ""
	c.Env = []string{"HTTP_PROXY=invalid"}
	if _, err = c.Start("vm-4"); err == nil {
		t.Fatal("unvalidated exec request")
	}
}
