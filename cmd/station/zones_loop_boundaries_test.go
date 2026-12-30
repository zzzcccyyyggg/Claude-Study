package main

import (
	"testing"
	"time"
)

// This uses the same elapsed millisecond observations as the connection
// reference. A subsecond wall-clock offset must not alter the retry instant.
func TestZoneConnectionFractionalRecheck(t *testing.T) {
	for _, offset := range []time.Duration{0, 237 * time.Millisecond} {
		t.Run(offset.String(), func(t *testing.T) {
			f := collectionStart(t, false)
			f.z.now = f.z.now.Add(offset)
			f.z.history.Epoch = f.z.now
			f.send(turnsRoster("甲"), "roster")
			probe := func(ms int, env []string, result string, check bool, code int) {
				t.Helper()
				input := bridgeTickInput{ElapsedMS: ms}
				if env != nil {
					input.Connection = &bridgeConnectionInput{Environments: env}
				}
				got := f.tick(input)
				if got["result"] != result || got["exit_code"] != code || got["recheck"] != check || len(got["items"].([]row)) != 0 {
					t.Fatalf("unexpected transition after %d ms: %v", ms, got)
				}
			}
			probe(0, []string{}, "not-ready", false, 0)
			probe(60999, nil, "not-ready", true, 0)
			// Binary64 subtraction of the two absolute readings falls just
			// below 30. A duration rounded to milliseconds would fire now.
			probe(30000, []string{"ws01"}, "not-ready", false, 0)
			if !f.z.connectionDown() || f.z.loop.connection.active.Why != "no-orca" {
				t.Fatal("candidate applied before the scheduled probe")
			}
			f.restart()
			probe(1, nil, "reload", true, 4)
			probe(1, nil, "running", false, 0)
			checkRestoredPeers(f)
		})
	}
}

func TestZoneConnectionFractionalNotices(t *testing.T) {
	f := disconnectedFlow(t)
	f.tick(bridgeTickInput{ElapsedMS: 4002})
	checkDisconnected(f, "p-start", "甲", "", true)
	checkDisconnected(f, "g-start", "甲组", "张三", true)
	f.tick(bridgeTickInput{ElapsedMS: 60000})
	checkDisconnected(f, "p-early", "甲", "", false)
	checkDisconnected(f, "g-early", "甲组", "李四", false)
	f.tick(bridgeTickInput{ElapsedMS: 1})
	checkDisconnected(f, "p-due", "甲", "", true)
	checkDisconnected(f, "g-due", "甲组", "李四", true)
}

func TestZoneConnectionScreenNonmember(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("甲"), "roster")
	boot := f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Environments: []string{}}, Screen: loopView("甲", "先前记录")})
	if boot["result"] != "not-ready" {
		t.Fatal(boot)
	}
	const title = "项目组(3)"
	const previous = "@助手 先前记录"
	f.tick(bridgeTickInput{ElapsedMS: 1, Screen: loopView(title, previous)})
	view := loopView(title, previous, "@助手 非成员")
	view.Rows[1].Sender = "未登记"
	got := f.tick(bridgeTickInput{ElapsedMS: 4, Screen: view})
	checkDrop := func(r row, reason string) {
		t.Helper()
		items := r["items"].([]row)
		if len(items) != 1 || items[0]["action"] != "drop" || items[0]["reason"] != reason || items[0]["text"] != nil || items[0]["to"] != nil {
			t.Fatal("expected a drop without a reply", reason, r)
		}
		if !f.z.dispatch.lastIn.Equal(f.z.now) || len(f.z.loop.connection.groups) != 0 || len(f.z.loop.told) != 0 ||
			len(f.z.dispatch.notes) != 0 || len(f.z.turns) != 0 || len(f.z.queue.Pending()) != 0 {
			t.Fatal("nonmember changed the notification or dispatch queue", r)
		}
	}
	checkDrop(got, "not-member")
	f.restart()
	if repeated := f.tick(bridgeTickInput{ElapsedMS: 1, Screen: view}); len(repeated["items"].([]row)) != 0 {
		t.Fatal("replayed a committed group bubble", repeated)
	}
	noSender := loopView(title, previous, "@助手 非成员", "@助手 未知发言人")
	noSender.Rows[1].Sender = "未登记"
	noSender.Rows[2].Sender = ""
	checkDrop(f.tick(bridgeTickInput{ElapsedMS: 1, Screen: noSender}), "no-sender")
	// The first authorized sender still gets the group's initial notice.
	checkDisconnected(f, "member", "项目组", "张三", true)
	if tick := f.tick(bridgeTickInput{ElapsedMS: 30000, Connection: &bridgeConnectionInput{Environments: []string{"ws01"}}}); tick["result"] != "reload" {
		t.Fatal(tick)
	}
	checkRestoredPeers(f)
	f.tick(bridgeTickInput{})
	if repeated := f.tick(bridgeTickInput{Screen: noSender}); len(repeated["items"].([]row)) != 0 || len(f.z.queue.Pending()) != 0 {
		t.Fatal("reconnected bridge replayed an ineligible group message", repeated)
	}
}
