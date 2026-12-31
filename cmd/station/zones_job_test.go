package main

import (
	"reflect"
	"strings"
	"testing"
	"wscompute/proto"
	"wscompute/workspace"
)

func newJobRequest(f *collectionFlow, via bool) (string, string) {
	f.t.Helper()
	id := f.send(collectionMsg("request"), "forward")["id"].(string)
	op := "act"
	if via {
		f.send(assistCommand(id, ""), "assistant")
		op = "compute"
	}
	req := zoneInput{Op: op, ID: id, Task: "自检", Mode: "background"}
	job := f.send(req, "submitted")["job"].(string)
	f.reject(req)
	f.reject(zoneInput{Op: "act", ID: id, Answer: "抢答"})
	f.reject(zoneInput{Op: "wait", ID: id})
	f.reject(zoneInput{Op: "wait", ID: job, Slot: 2})
	f.reject(zoneInput{Op: "lost-jobs"})
	f.reject(zoneInput{Op: "recover"})
	f.reject(zoneInput{Op: "peek"})
	return id, job
}

func TestStationJobColdStart(t *testing.T) {
	for _, via := range []bool{false, true} {
		f := newInflightFixture(t)
		id, job := newJobRequest(f.collectionFlow, via)
		before := len(f.z.history.Events)
		f.reopen(true)
		for range 2 {
			if len(f.z.history.Events) != before+1 || f.z.history.Events[before].Request.Op != "lost-jobs" || len(f.z.slots) != 0 || f.z.turns[id].job != nil {
				t.Fatal("lost submission was not closed exactly once")
			}
			f.reject(zoneInput{Op: "wait", ID: job})
			f.reject(zoneInput{Op: "cancel", ID: job})
			f.reject(assistCommand(id, "重放"))
			f.reopen(false)
		}

		r := f.send(zoneInput{Op: "peek"}, "outbox")
		if r["request"] != id || !strings.Contains(strings.Join(r["parts"].([]string), ""), "结果未知") {
			t.Fatal(r)
		}
		f.confirm(r)
		f.reopen(true)
		f.reject(zoneInput{Op: "peek"})
	}
}

func TestStationJobRemoval(t *testing.T) {
	for _, op := range []string{"roster", "panel", "stations"} {
		t.Run(op, func(t *testing.T) {
			f := collectionStart(t, false)
			_, job := newJobRequest(f, false)
			switch op {
			case "roster":
				f.send(controlRoster("新联系人"), "roster")
				f.send(controlRoster("主控"), "roster")
				f.reject(zoneInput{Op: "peek"})
				if jobs := f.send(zoneInput{Op: "jobs"}, "jobs")["jobs"].([]proto.ActiveJob); len(jobs) != 0 {
					t.Fatal(jobs)
				}
			case "panel":
				f.panel("POST", "/ws01/compute/disconnect", `{"slot":1}`, 200)
			case "stations":
				_, ss, e := f.z.manager.StationInventory("ws01")
				if e != nil || len(ss) < 2 {
					t.Fatal(ss, e)
				}
				keep := []workspace.Station{ss[1]}
				f.send(zoneInput{Op: "stations", ID: "ws01", Stations: &keep, Mode: "single"}, "stations")
			}
			f.reject(zoneInput{Op: "wait", ID: job})
			f.restart()
			if f.z.jobsLost || f.z.hasPendingJob() || len(f.z.jobOwners) != 0 {
				t.Fatal("orphaned job after disconnect")
			}
			if op != "roster" {
				r := f.send(zoneInput{Op: "peek"}, "outbox")
				if !strings.Contains(strings.Join(r["parts"].([]string), ""), "结果未知") {
					t.Fatal(r)
				}
			}
		})
	}
}

func TestStationJobResultReplay(t *testing.T) {
	f := collectionStart(t, false)
	_, job := newJobRequest(f, false)
	n := len(f.z.history.Events)
	jobs := f.send(zoneInput{Op: "jobs"}, "jobs")["jobs"].([]proto.ActiveJob)
	if len(jobs) != 1 || jobs[0].ID != job || len(f.z.history.Events) != n {
		t.Fatal(jobs)
	}

	q := zoneInput{Op: "wait", ID: job}
	f.send(q, "completed")
	f.reject(q)
	reply := f.send(zoneInput{Op: "peek"}, "outbox")
	f.restart()
	if f.z.jobsLost || len(f.z.slots) != 0 || !reflect.DeepEqual(reply, f.send(zoneInput{Op: "peek"}, "outbox")) {
		t.Fatal("replayed job was reissued or lost")
	}
	f.confirm(reply)
	f.restart()
	f.reject(q)
	f.reject(zoneInput{Op: "peek"})
}

func TestStationJobSnapshotRecoveryRoom(t *testing.T) {
	f := collectionStart(t, false)
	newJobRequest(f, false)
	h := f.z.history
	prev := h.Events
	h.Events = make([]zoneRecord, historyCount)
	if f.z.roomForRecovery("") {
		t.Fatal("accepted history without a recovery slot")
	}
	h.Events = h.Events[:historyCount-1]
	if !f.z.roomForRecovery("") || f.z.roomForRecovery("other") {
		t.Fatal("wrong recovery reservation")
	}
	h.Events = prev
	f.restart()
	if !f.z.jobsLost || f.z.hasPendingJob() {
		t.Fatal("snapshot recovery skipped")
	}
	f.restart()
	if f.z.jobsLost {
		t.Fatal("repeated warning")
	}
}

func TestStationJobPartialRetirement(t *testing.T) {
	for _, id := range []string{"ws01", "ws02"} {
		t.Run(id, func(t *testing.T) {
			f := collectionStart(t, false)
			_, job := newJobRequest(f, true)
			r := retireAdmin(f, false, `{"failStep":"删除网络"}`, "destroy", id, "--delete-home")
			if r["changed"] != true || r["step"] != "删除网络" {
				t.Fatal(r)
			}
			if f.z.hasPendingJob() || len(f.z.jobOwners) != 0 || len(f.z.slots) != 0 {
				t.Fatal("lost connection still owns live jobs")
			}
			f.reject(zoneInput{Op: "wait", ID: job})
			f.restart()
			if f.z.jobsLost || f.z.hasPendingJob() {
				t.Fatal("partial retirement was not replayed")
			}
		})
	}
}

func TestStationJobStatusBeforeWait(t *testing.T) {
	if out, ok := pcActiveLines(nil); !ok || out != "还没有任务" {
		t.Fatal(out)
	}
	name := strings.Repeat("测", 79)
	list := []proto.ActiveJob{{ID: "job-2", Task: "打包\n", State: "running"},
		{ID: "vm-a", Task: name + "\u202ex", State: "cancelled"}}
	if out, ok := pcActiveLines(list); !ok || out != "job-2  打包?  运行中\nvm-a  "+name+"?  已取消" {
		t.Fatal(out)
	}
	for _, j := range []proto.ActiveJob{{ID: "a", State: "?"}, {ID: "bad\n", State: "done"}} {
		if out, ok := pcActiveLines(append(list, j)); ok || out != "" {
			t.Fatal("partial list after malformed observation", out)
		}
	}
	f := collectionStart(t, false)
	id, job := newJobRequest(f, true)
	request := zoneInput{Op: "assistant-status"}
	n := len(f.z.history.Events)
	items := f.send(request, "assistant-status")["items"].([]row)
	if len(items) != 1 || items[0]["id"] != id || items[0]["job"] != job || items[0]["next"] != "wait-station" || items[0]["can_compute"] != false || items[0]["has_result"] != false || items[0]["receipt_state"] != f.z.turns[id].job.state || len(f.z.history.Events) != n {
		t.Fatal(items)
	}
	// Compaction must not hide a receipt for a job still listed by the worker.
	f.z.jobOwners = nil
	if len(f.send(zoneInput{Op: "jobs"}, "jobs")["jobs"].([]proto.ActiveJob)) != 1 {
		t.Fatal("live receipt missing after compaction")
	}
	f.send(zoneInput{Op: "wait", ID: job}, "completed")
	items = f.send(request, "assistant-status")["items"].([]row)
	if len(items) != 1 || items[0]["job"] != nil || items[0]["has_result"] != true || items[0]["can_compute"] != false {
		t.Fatal(items)
	}
	f.restart()
	if !reflect.DeepEqual(items, f.send(request, "assistant-status")["items"]) {
		t.Fatal("receipt did not survive replay")
	}
}

func TestStationJobHistoryBudget(t *testing.T) {
	for _, durable := range []bool{true, false} {
		var f *collectionFlow
		if durable {
			f = newInflightFixture(t).collectionFlow
		} else {
			f = collectionStart(t, false)
		}
		id := f.send(collectionMsg("budget"), "forward")["id"].(string)
		req := zoneInput{Op: "act", ID: id, Task: "自检", Mode: "background"}
		step := zoneInput{Op: "advance", Seconds: 1}
		for len(f.z.history.Events) < historyCount-5 {
			f.send(step, "flushed")
		}
		h := f.z.history
		// At 509 records a new launch would leave only two events.
		old := h.Events
		h.Events = append(h.Events, zoneRecord{}, zoneRecord{})
		f.reject(req)
		if len(f.z.slots) != 0 || !f.z.queue.Ready(id) {
			t.Fatal("station opened before checking room for wait")
		}
		h.Events = old
		job := f.send(req, "submitted")["job"].(string)
		cancelled := f.send(zoneInput{Op: "cancel", ID: job}, "cancel")
		want := job + "  自检  " + pcExecState(cancelled["state"].(string))
		if cancelled["state"] == "done" {
			want += "  离线任务目录读写校验通过"
		} else if cancelled["state"] == "cancelling" && cancelled["stdout"] != want {
			// A worker may still be waiting for the file lane.
			want += "  处理中"
		}
		if cancelled["exit_code"] != 0 || cancelled["stdout"] != want {
			t.Fatal(cancelled)
		}
		f.reject(step)
		if !durable {
			saved := h.Events
			h.Events = make([]zoneRecord, historyCount)
			f.reject(zoneInput{Op: "checkpoint"})
			h.Events = saved
		}
		if v, err := f.z.event(t.Context(), zoneInput{Op: "wait", ID: job}); err != nil || v["action"] != "completed" && v["action"] != "cancelled" {
			t.Fatal(v, err)
		}
		peek := f.send(zoneInput{Op: "peek"}, "outbox")
		f.send(zoneInput{Op: "ack", ID: peek["id"].(string)}, "ack")
		if h.full || len(h.Events) != historyCount {
			t.Fatal(h.full, len(h.Events))
		}
		f.restart()
		if len(f.z.queue.Pending()) != 0 {
			t.Fatal("lost delivery at history limit")
		}
	}
}

func TestStationJobGroupMembership(t *testing.T) {
	f := collectionStart(t, false)
	f.send(controlRoster("主控", "张三", "李四"), "roster")
	id := f.send(inflightGroupInput(), "forward")["id"].(string)
	job := f.send(zoneInput{Op: "act", ID: id, Task: "自检", Mode: "background"}, "submitted")["job"].(string)
	f.send(controlRoster("主控", "张三"), "roster")

	listed := func() int { return len(f.send(zoneInput{Op: "jobs"}, "jobs")["jobs"].([]proto.ActiveJob)) }
	if listed() != 1 {
		t.Fatal("unrelated departure hid an active job")
	}
	f.send(zoneInput{Op: "wait", ID: job}, "completed")
	if listed() != 1 {
		t.Fatal("lost completed job for retained member")
	}
	f.send(controlRoster("主控", "李四"), "roster")
	f.send(controlRoster("主控", "李四", "张三"), "roster")
	if listed() != 0 {
		t.Fatal("revoked group receipt came back")
	}
	f.restart()
}
