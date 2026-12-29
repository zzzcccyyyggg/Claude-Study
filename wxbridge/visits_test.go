package wxbridge

import (
	"slices"
	"testing"
	"time"
)

func visitFixture() VisitInput {
	return VisitInput{Peers: []VisitPeer{
		{Name: "甲", Baseline: true}, {Name: "乙", Baseline: true}, {Name: "丙", Baseline: true},
		{Name: "项目组", Group: true, Baseline: true}, {Name: "讨论组", Group: true, Baseline: true},
	}, Current: "甲", Idle: true}
}
func visitStep(t *testing.T, v *Visits, at time.Duration, q VisitInput, action, peer string) VisitResult {
	t.Helper()
	r, err := v.Step(epoch.Add(at), q)
	if err != nil || r.Action != action || r.Peer != peer {
		t.Fatalf("want %q %q: %#v %v", action, peer, r, err)
	}
	return r
}

func TestVisitsPrimeRetryAndBaseline(t *testing.T) {
	var v Visits
	q := visitFixture()
	q.Peers[0].Baseline = false
	q.Peers[1].Baseline = false
	q.Peers[3].Baseline = false
	q.Failed = []string{"乙"}
	q.Unread = []string{"丙"}
	r := visitStep(t, &v, 0, q, "switch-unread", "丙")
	if !r.Checked || !slices.Equal(r.Attempts, []string{"乙", "丙"}) {
		t.Fatal(r)
	}
	q.Current = "丙"
	q.Unread = nil
	q.Failed = nil
	q.Peers[0].Baseline = true
	visitStep(t, &v, time.Second, q, "read", "丙")
	if _, err := v.AfterRead(epoch.Add(time.Second), "丙", false, nil); err != nil {
		t.Fatal(err)
	}
	visitStep(t, &v, 2*time.Second, q, "prime", "项目组")
	q.Peers[3].Baseline = true
	visitStep(t, &v, time.Minute-time.Nanosecond, q, "read", "丙")
	r = visitStep(t, &v, time.Minute, q, "prime", "乙")
	if r.Checked {
		t.Fatal(r)
	}
	// Selecting a baseline does not silently mark it as established.
	visitStep(t, &v, time.Minute+time.Second, q, "prime", "乙")
	v.Reset()
	q = visitFixture()
	q.Peers[0].Baseline = false
	visitStep(t, &v, 0, q, "read", "甲")
	q.HasSnapshot = true
	visitStep(t, &v, time.Second, q, "prime", "甲")
}

func TestVisitsListPriorityAndGroupMentions(t *testing.T) {
	var v Visits
	q := visitFixture()
	r := visitStep(t, &v, 0, q, "read", "甲")
	if !r.Checked {
		t.Fatal("initial list not inspected")
	}
	q.Unread = []string{"甲", "项目组", "陌生人", "丙", "乙"}
	q.Mentions = []string{"甲", "项目组", "讨论组"}
	q.Failed = []string{"丙"}
	if visitStep(t, &v, 20*time.Second-time.Nanosecond, q, "read", "甲").Checked {
		t.Fatal("early list check")
	}
	r = visitStep(t, &v, 20*time.Second, q, "switch-unread", "乙")
	if !slices.Equal(r.Attempts, []string{"丙", "乙"}) || r.ViaMention != "" {
		t.Fatal(r)
	}
	q.Current = "乙"
	q.Unread = nil
	q.ListChanged = true
	visitStep(t, &v, 35*time.Second-time.Nanosecond, q, "read", "乙")
	r = visitStep(t, &v, 35*time.Second, q, "switch-unread", "项目组")
	if r.ViaMention != "项目组" {
		t.Fatal(r)
	}
	q.Current = "项目组"
	r = visitStep(t, &v, 36*time.Second, q, "read", "项目组")
	if r.ViaMention != "项目组" || r.Checked {
		t.Fatal(r)
	}
	cleared, err := v.AfterRead(epoch.Add(36*time.Second), "项目组", false, nil)
	if err != nil || cleared.ViaMention != "项目组" {
		t.Fatal(cleared, err)
	}
	q.Mentions = []string{"讨论组"}
	visitStep(t, &v, 37*time.Second, q, "switch-unread", "讨论组")
	q.Current = "项目组"
	if r := visitStep(t, &v, 38*time.Second, q, "read", "项目组"); r.ViaMention != "" {
		t.Fatal("carried mention to wrong group")
	}
}

func TestVisitsIdleReturnAndWithdrawal(t *testing.T) {
	for _, mode := range []string{"back", "new", "failed", "group", "removed"} {
		t.Run(mode, func(t *testing.T) {
			var v Visits
			q := visitFixture()
			q.Peers = slices.Delete(q.Peers, 2, 3)
			q.Current = "甲"
			if mode == "group" {
				q.Current = "项目组"
			}
			visitStep(t, &v, 0, q, "read", q.Current)
			q.Idle = false
			visitStep(t, &v, 5*time.Minute, q, "read", q.Current)
			q.Idle = true
			dest := "乙"
			if mode == "group" {
				dest = "甲"
			}
			visitStep(t, &v, 301*time.Second, q, "switch-visit", dest)
			q.Current = dest
			if mode == "removed" {
				q.Peers = q.Peers[1:]
			}
			visitStep(t, &v, 302*time.Second, q, "read", dest)
			var failed []string
			if mode == "failed" {
				failed = []string{"甲"}
			}
			r, err := v.AfterRead(epoch.Add(302*time.Second), dest, mode == "new", failed)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "back" {
				if r.Action != "switch-back" || r.Peer != "甲" {
					t.Fatal(r)
				}
				return
			}
			if r.Action != "read" || r.Peer != dest || (len(r.Attempts) > 0) != (mode == "failed") {
				t.Fatal(r)
			}
			again, err := v.AfterRead(epoch.Add(303*time.Second), dest, false, nil)
			if err != nil || again.Action != "read" || len(again.Attempts) != 0 {
				t.Fatal(again, err)
			}
		})
	}
}

func TestVisitsWantedSwitchesAndStaleRead(t *testing.T) {
	var v Visits
	q := visitFixture()
	q.Current = "未知会话"
	q.OutboxTo = "乙"
	q.Switchable = []string{}
	visitStep(t, &v, 0, q, "wrong-chat", "乙")
	q.Switchable = nil
	visitStep(t, &v, 0, q, "switch-wanted", "乙")
	q.OutboxTo = "未知会话"
	visitStep(t, &v, 0, q, "switch-wanted", "甲")
	q.Paused = true
	visitStep(t, &v, 0, q, "idle", "")
	q = visitFixture()
	if err := v.Switched(epoch, "甲"); err != nil {
		t.Fatal(err)
	}
	q.Unread = []string{"乙"}
	visitStep(t, &v, 0, q, "read", "甲")
	if _, err := v.AfterRead(epoch, "甲", false, nil); err != nil {
		t.Fatal(err)
	}
	q.Unread = nil
	if visitStep(t, &v, time.Minute-time.Nanosecond, q, "read", "甲").Reread {
		t.Fatal("early reread")
	}
	if !visitStep(t, &v, time.Minute, q, "read", "甲").Reread {
		t.Fatal("missing reread")
	}
	q.Peers = append(q.Peers, q.Peers[0])
	if _, err := v.Step(epoch.Add(time.Minute), q); err == nil {
		t.Fatal("duplicate name")
	}
	if err := v.Switched(epoch.Add(time.Minute), "乙"); err != nil {
		t.Fatal("invalid input destroyed roster")
	}
	visitStep(t, &v, 2*time.Minute, VisitInput{}, "idle", "")
	if _, err := v.AfterRead(epoch.Add(2*time.Minute), "乙", false, nil); err == nil {
		t.Fatal("accepted removed peer")
	}
}
