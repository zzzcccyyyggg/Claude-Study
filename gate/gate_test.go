package gate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"wscompute/proto"
)

func TestAllTierCombinations(t *testing.T) {
	tiers := func(bits int) []string {
		var v []string
		for i, k := range []string{"task", "script", "native"} {
			if bits&(1<<i) != 0 {
				v = append(v, k)
			}
		}
		return v
	}
	for server := 0; server < 8; server++ {
		for set := 0; set < 8; set++ {
			for user := 0; user < 8; user++ {
				s := Snapshot{Policy: PolicyFile{Server: tiers(server), Set: tiers(set)}, Station: &proto.StationStatus{Tiers: tiers(user)}}
				if !slices.Equal(s.Status().Effective, tiers(server&set&user)) {
					t.Fatal(server, set, user)
				}
				s.Station.Paused = true
				if len(s.Status().Effective) != 0 || s.Status().Reason != "电脑主人暂停了本地算力站" {
					t.Fatal(s.Status())
				}
			}
		}
	}
	if !slices.Equal(clean([]string{"native", "x", "script", "native", "task"}), tiers(7)) {
		t.Fatal("order")
	}
}

func TestPolicyAndStatus(t *testing.T) {
	g := Gate{}
	g.cfg.PolicyPath = filepath.Join(t.TempDir(), "policy.json")
	if st := g.pcStatus(); !st.Online || !strings.Contains(st.Reason, "没报状态") {
		t.Fatal(st)
	}
	g.status = &proto.StationStatus{Tiers: []string{"native"}, VMState: "unknown", UpdateTarget: "other", VMDesktopConnected: new(bool)}
	if g.pcStatus().Reason != "这台服务器安装时没开本地算力站的任何一档" {
		t.Fatal(g.pcStatus())
	}
	if err := os.WriteFile(g.cfg.PolicyPath, []byte("{\"server\":[\"native\"],\"set\":[\"native\"]}"), 0600); err != nil {
		t.Fatal(err)
	}
	g.cfg.StationKeyID = "fixture"
	g.sess = &proto.Session{Caps: []string{"stream", "vm-exec", "vm-toolchain", "vm-project-sync"}}
	if g.pcStatus().VMSyncSupported {
		t.Fatal("region capability missing")
	}
	g.sess.Caps = append(g.sess.Caps, "workspace-region")
	st := g.pcStatus()
	if !st.VMSyncSupported || !st.VMToolchainSupported || st.UpdateTarget != "" || st.VMState != "" || st.VMDesktopConnected == nil || *st.VMDesktopConnected {
		t.Fatal(st)
	}
	if err := os.WriteFile(g.cfg.PolicyPath, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if len(g.pcStatus().Effective) > 0 {
		t.Fatal("invalid policy")
	}
}

func TestWorkload(t *testing.T) {
	a, b := strings.Repeat("a", 26), "vm-"+strings.Repeat("d", 26)
	w := proto.Workload{MaxJobs: 4, CPUPercent: 10, MemoryMB: 512, Running: []proto.ActiveJob{
		{ID: b, State: "running", Task: "虚拟机命令"}, {ID: a, State: "cancelling", Task: "other"},
		{ID: a, State: "running", Task: "自检"}, {ID: "bad", Task: "x", State: "running"}}}
	out := cleanWorkload(&w)
	if out == nil || len(out.Running) != 2 || out.Running[0].Task != "任务" || out.Running[1].ID != b {
		t.Fatal(out)
	}
	w.Running = make([]proto.ActiveJob, 17)
	if cleanWorkload(&w) != nil {
		t.Fatal("too many jobs")
	}
	w.Running = nil
	w.CPUPercent = 101
	if cleanWorkload(&w) != nil {
		t.Fatal("bad CPU")
	}
}
func TestSlidingWindow(t *testing.T) {
	var w requestWindow
	tm := time.Unix(100, 0)
	for i := 0; i < 64; i++ {
		if !w.take(tm) {
			t.Fatal(i)
		}
	}
	if w.take(tm.Add(time.Second-time.Nanosecond)) || !w.take(tm.Add(time.Second)) {
		t.Fatal("1s boundary")
	}
}
func TestReplayRejectsUnsupported(t *testing.T) {
	var r Replay
	m, e := r.Handle(proto.Msg{T: "missing", ID: 42})
	if e != nil || m.ID != 42 || m.T != "error" {
		t.Fatal(m, e)
	}
	for i := 1; i <= 64; i++ {
		m, e = r.Handle(proto.Msg{T: "status", ID: 42})
	}
	var b proto.ErrorBody
	if e != nil || m.Decode(&b) != nil || b.Code != "busy" {
		t.Fatal(m, e)
	}
}
