package main

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"wscompute/gate"
	"wscompute/proto"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

func newTestSupervisor(t *testing.T, empty bool) *zoneSupervisor {
	t.Helper()
	root := t.TempDir()
	s, err := wxbridge.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	p := &zoneSupervisor{store: s, empty: empty, stations: map[stationAddress]*ownedStation{}}
	t.Cleanup(p.close)
	if got, e := p.start(t.Context()); e != nil || got != (workspaceCounts{}) {
		t.Fatal(got, e)
	}
	if other, e := wxbridge.OpenStore(root); !errors.Is(e, wxbridge.ErrStoreBusy) {
		if other != nil {
			_ = other.Close()
		}
		t.Fatal("lost exclusive store lock", e)
	}
	return p
}

func supervisedStep(t *testing.T, p *zoneSupervisor, q zoneInput, action string) row {
	t.Helper()
	b, e := json.Marshal(q)
	if e != nil {
		t.Fatal(e)
	}
	reply, e := p.input(t.Context(), b)
	var got row
	if e != nil || json.Unmarshal(reply, &got) != nil || got["action"] != action {
		t.Fatalf("%s expected %s: %s %v", q.Op, action, reply, e)
	}
	return got
}

func supervisedJob(t *testing.T, p *zoneSupervisor) (string, string, *localSlot) {
	t.Helper()
	id := supervisedStep(t, p, collectionMsg("original"), "forward")["id"].(string)
	q := zoneInput{Op: "act", Mode: "background", ID: id, Task: "自检"}
	job := supervisedStep(t, p, q, "submitted")["job"].(string)
	for _, owner := range p.stations {
		if len(p.stations) == 1 && owner.slot.checks[job].task == q.Task && owner.slot.worker != nil {
			return id, job, owner.slot
		}
	}
	t.Fatal("missing live station")
	return "", "", nil
}

func TestSupervisorPreservesStationAcrossChildExit(t *testing.T) {
	p := newTestSupervisor(t, false)
	id, job, s := supervisedJob(t, p)
	child, station, seq, doc := p.child, s.worker, s.seq, p.committed
	supervisedStep(t, p, zoneInput{Op: "restart-workspace", ID: id}, "error")
	if child != p.child {
		t.Fatal("malformed restart replaced child")
	}
	info := supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
	if info["jobs"] != float64(1) || info["stations"] != float64(1) || child.connected() || p.child == child || p.committed != doc {
		t.Fatal(info)
	}
	child = p.child
	if e := child.proc.Kill(); e != nil {
		t.Fatal(e)
	}
	select {
	case <-child.done:
	case <-time.After(10 * time.Second):
		t.Fatal("child did not exit")
	}
	supervisedStep(t, p, zoneInput{Op: "status"}, "status")
	if p.child == child || s.seq != seq || s.worker != station || s.disconnected() || p.committed != doc {
		t.Fatal("replay changed the station, contacted it, or rewrote the transcript")
	}
	supervisedStep(t, p, zoneInput{Op: "recover"}, "error")
	supervisedStep(t, p, zoneInput{Op: "wait", ID: id}, "error")
	if s.seq != seq {
		t.Fatal("invalid request contacted the station")
	}
	wait := zoneInput{Op: "wait", ID: job}
	got := supervisedStep(t, p, wait, "completed")
	if got["id"] != id || got["job"] != job || s.seq <= seq || len(s.checks) != 0 {
		t.Fatal(got)
	}
	supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
	supervisedStep(t, p, wait, "error")
	out := supervisedStep(t, p, zoneInput{Op: "peek"}, "outbox")
	if out["request"] != id || !strings.Contains(out["parts"].([]any)[0].(string), "自检已完成") {
		t.Fatal(out)
	}
}

func TestSupervisorRejectsRollbackAndStaleLease(t *testing.T) {
	p := newTestSupervisor(t, false)
	var prior savedZones
	if e := p.store.Load("session.json", &prior); e != nil {
		t.Fatal(e)
	}
	_, _, s := supervisedJob(t, p)
	seq := s.seq
	if e := p.store.Save("session.json", prior); e != nil {
		t.Fatal(e)
	}
	if _, e := p.start(t.Context()); !errors.Is(e, errRestore) || s.seq != seq || p.child.connected() {
		t.Fatal(e)
	}
	z, e := newZones()
	if e != nil {
		t.Fatal(e)
	}
	defer z.close()
	key := z.address(1)
	key.Allocation++
	pipe := workspacePipe{boot: &workspaceBoot{Leases: []stationLease{{Address: key, Online: true}}}}
	if pipe.reattach(z) == nil || len(z.slots) != 0 {
		t.Fatal("reused allocation inherited a station")
	}
}

func TestSupervisorLostStationIsNeverReplacedForWait(t *testing.T) {
	scratch := t.TempDir()
	for _, key := range []string{"TMP", "TMPDIR", "TEMP"} {
		t.Setenv(key, scratch)
	}
	p := newTestSupervisor(t, false)
	id, job, s := supervisedJob(t, p)
	if e := s.worker.Kill(); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(10 * time.Second)
	for !s.disconnected() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !s.disconnected() {
		t.Fatal("station stayed connected")
	}
	info := supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
	if info["stations"] != float64(0) || info["jobs"] != float64(0) {
		t.Fatal(info)
	}
	wait := zoneInput{Op: "wait", ID: job}
	got := supervisedStep(t, p, wait, "lost")
	if got["state"] != "unknown" || got["id"] != id {
		t.Fatal(got)
	}
	supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
	supervisedStep(t, p, wait, "error")
	out := supervisedStep(t, p, zoneInput{Op: "peek"}, "outbox")
	if !strings.Contains(out["parts"].([]any)[0].(string), "结果未知") {
		t.Fatal(out)
	}
	for _, owner := range p.stations {
		if owner.slot != s {
			t.Fatal("station replaced while waiting")
		}
	}
	p.close()
	if entries, err := os.ReadDir(scratch); err != nil || len(entries) != 0 {
		t.Fatal("station scratch survived process exit", entries, err)
	}
}

func TestSupervisorRechecksAuthority(t *testing.T) {
	for _, action := range []string{"suspend", "remove", "switch"} {
		t.Run(action, func(t *testing.T) {
			p := newTestSupervisor(t, false)
			_, job, s := supervisedJob(t, p)
			wait := zoneInput{Op: "wait", ID: job}
			restart := zoneInput{Op: "restart-workspace"}
			switch action {
			case "suspend":
				supervisedStep(t, p, zoneInput{Op: "zone-stop", Zone: "work"}, "zone-stopped")
				supervisedStep(t, p, restart, "restarted")
				seq := s.seq
				supervisedStep(t, p, wait, "error")
				if seq != s.seq {
					t.Fatal("suspended route reached the station")
				}
				supervisedStep(t, p, zoneInput{Op: "zone-start", Zone: "work"}, "zone-started")
			case "remove":
				supervisedStep(t, p, controlRoster("别人"), "roster")
				supervisedStep(t, p, restart, "restarted")
				supervisedStep(t, p, controlRoster("主控"), "roster")
				supervisedStep(t, p, wait, "error")
				if len(s.checks) != 0 {
					t.Fatal("removed contact kept job rights")
				}
				if jobs := supervisedStep(t, p, zoneInput{Op: "jobs"}, "jobs")["jobs"].([]any); len(jobs) != 0 {
					t.Fatal(jobs)
				}
				return
			case "switch":
				supervisedStep(t, p, zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
				supervisedStep(t, p, zoneInput{Op: "select", Slot: 2}, "selected")
				supervisedStep(t, p, restart, "restarted")
			}
			got := supervisedStep(t, p, wait, "completed")
			if got["slot"] != float64(1) || len(p.stations) != 1 {
				t.Fatal(got)
			}
			if action == "switch" && supervisedStep(t, p, zoneInput{Op: "status"}, "status")["slot"] != float64(2) {
				t.Fatal("wait changed active slot")
			}
		})
	}
}

func TestSupervisorEmptyAndCold(t *testing.T) {
	p := newTestSupervisor(t, true)
	supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
	if r := supervisedStep(t, p, zoneInput{Op: "status"}, "status"); r["work"] != "" || r["comm"] != "" {
		t.Fatal(r)
	}
	q := newTestSupervisor(t, false)
	id, job, _ := supervisedJob(t, q)
	q.child.close()
	q.child = nil
	for a, owner := range q.stations {
		owner.slot.close()
		delete(q.stations, a)
	}
	z, e := loadStored(t.Context(), q.store, false)
	if e != nil {
		t.Fatal(e)
	}
	defer z.close()
	if !z.jobsLost || z.turns[id].job != nil || z.findStationJob(job) != nil {
		t.Fatal("cold process inherited live channels")
	}
}

func TestSupervisorReclaimsArchivesAfterCrash(t *testing.T) {
	p := newTestSupervisor(t, false)
	id := supervisedStep(t, p, collectionMsg("overflow"), "forward")["id"].(string)
	supervisedStep(t, p, zoneInput{Op: "act", ID: id, Answer: strings.Repeat("测试分段。", 1100)}, "completed")
	list := zoneInput{Op: "archive-list", Mode: "outbox"}
	before := supervisedStep(t, p, list, "archive-list")
	dir := p.scratch
	files, e := os.ReadDir(dir)
	if e != nil || len(files) == 0 || len(before["entries"].([]any)) != 1 {
		t.Fatal(e, files)
	}
	if e = p.child.proc.Kill(); e != nil {
		t.Fatal(e)
	}
	supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
	if _, e = os.Stat(dir); !errors.Is(e, os.ErrNotExist) || p.scratch == dir {
		t.Fatal("stale archive", e)
	}
	if got := supervisedStep(t, p, list, "archive-list"); rowHash(got) != rowHash(before) {
		t.Fatal(got)
	}
}

// Leave exactly free requests available. Spend the rest on local refusals
// that do not issue any station operation or affect the slot sequence.
func fillSlotWindow(t *testing.T, s *localSlot, free int) {
	t.Helper()
	time.Sleep(time.Second + 10*time.Millisecond)
	q, _ := proto.NewMsg("invalid", 1, struct{}{})
	for range 64 - free {
		reply, err := s.gateway.Handle(q)
		var b proto.ErrorBody
		if err != nil || reply.T != "error" || reply.Decode(&b) != nil || b.Code == "busy" {
			t.Fatal(reply, err)
		}
	}
}

func TestStationBusyPreservesSupervisedReceipt(t *testing.T) {
	p := newTestSupervisor(t, false)
	_, job, s := supervisedJob(t, p)
	prior := p.committed
	q := zoneInput{Op: "wait", ID: job}
	fillSlotWindow(t, s, 0)
	got := supervisedStep(t, p, q, "error")
	if got["error"] != gate.ErrLocalBusy.Error() || prior != p.committed || len(s.checks) != 1 {
		t.Fatal("temporary refusal consumed receipt", got)
	}
	supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
	time.Sleep(time.Second + 10*time.Millisecond)
	if got = supervisedStep(t, p, q, "completed"); got["job"] != job || len(s.checks) != 0 {
		t.Fatal(got)
	}
}

func TestPCReceiverBusyKeepsResumePoint(t *testing.T) {
	f, s, q, raw, dir := pauseReceiver(t)
	before := len(f.z.history.Events)
	fillSlotWindow(t, s, 1) // wait succeeds, get is refused
	seq := s.seq
	if _, err := f.z.event(t.Context(), q); !errors.Is(err, gate.ErrLocalBusy) || s.seq != seq+2 {
		t.Fatal(seq, s.seq, err)
	}
	if before != len(f.z.history.Events) || s.receivers[q.ID].dir != dir || !f.z.hasPendingJob() {
		t.Fatal("lost pending download")
	}
	time.Sleep(time.Second + 10*time.Millisecond)
	if got := f.send(q, "completed"); got["resumed_blocks"] != 1 {
		t.Fatal(got)
	}
	history := f.z.history.Events
	checkPackedResult(t, history[len(history)-1].Outcome.Job.File.Data, raw)
}

func TestSupervisorSelectedOffline(t *testing.T) {
	p := newTestSupervisor(t, false)
	_, job, s := supervisedJob(t, p)
	stations := []workspace.Station{{Slot: 1, Online: true}, {Slot: 2}}
	config := zoneInput{Op: "stations", ID: "ws01", Mode: "multi", Stations: &stations}
	supervisedStep(t, p, config, "stations")
	supervisedStep(t, p, zoneInput{Op: "select", Slot: 2}, "selected")
	supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
	seq, doc := s.seq, p.committed
	for _, op := range []string{"wait", "cancel"} {
		r := supervisedStep(t, p, zoneInput{Op: op, ID: job}, "error")
		if !strings.Contains(r["error"].(string), "当前选择的算力站离线") || s.seq != seq || p.committed != doc {
			t.Fatal("offline first hop fell through", r)
		}
	}
	stations[1].Online = true
	supervisedStep(t, p, config, "stations")
	got := supervisedStep(t, p, zoneInput{Op: "wait", ID: job}, "completed")
	if got["job"] != job || got["slot"] != float64(1) {
		t.Fatal(got)
	}
	if status := supervisedStep(t, p, zoneInput{Op: "status"}, "status"); status["slot"] != float64(2) {
		t.Fatal(status)
	}
}
