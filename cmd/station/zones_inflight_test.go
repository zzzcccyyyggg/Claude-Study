package main

import (
	"bytes"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

// Keep protocol actions and the final store commit separate. A restart
// without the commit leaves only the pre-handler record on disk.
type inflightFixture struct {
	*collectionFlow
	dir   string
	store *wxbridge.Store
}

func newInflightFixture(t *testing.T) *inflightFixture {
	t.Helper()
	dir := t.TempDir()
	z, s := restartSession(t, dir)
	return &inflightFixture{&collectionFlow{t, z}, dir, s}
}

func (f *inflightFixture) reopen(commit bool) {
	f.t.Helper()
	if commit {
		if err := f.z.save(f.store, ""); err != nil {
			f.t.Fatal(err)
		}
	}
	f.z.close()
	if err := f.store.Close(); err != nil {
		f.t.Fatal(err)
	}
	f.z, f.store = restartSession(f.t, f.dir)
}

func (f *inflightFixture) stored() savedZones {
	f.t.Helper()
	var rec savedZones
	if err := f.store.Load("session.json", &rec); err != nil {
		f.t.Fatal(err)
	}
	return rec
}

func (f *inflightFixture) verifyDuplicate(q zoneInput) {
	f.t.Helper()
	if row := f.send(q, "drop"); row["reason"] != "duplicate" {
		f.t.Fatal(row)
	}
	if f.stored().Incoming != nil {
		f.t.Fatal("duplicate rewrote interrupted input")
	}
}

func (f *inflightFixture) verifyNoNotice() {
	f.t.Helper()
	f.reject(zoneInput{Op: "dispatch-peek"})
	if got := f.send(zoneInput{Op: "status"}, "status"); got["pending"] != 0 || got["notices"] != 0 {
		f.t.Fatal(got)
	}
}

func inflightGroupInput() zoneInput {
	return zoneInput{Op: "message", Message: &wxbridge.Event{ID: "group-message", Side: "L", Title: "项目组(3)", Sender: "张三", Text: "@助手 请检查示例"}}
}

func TestZoneInflightStoreInterruption(t *testing.T) {
	for _, tc := range []struct {
		name       string
		q          zoneInput
		peer, want string
	}{
		{"private", restartMessage("private-message", "请核对  离线\n样本"), "主控", "你的「请核对 离线 样本」"},
		{"group", inflightGroupInput(), "项目组", "[群「项目组」] 微信桥处理群里的「@助手 请检查示例」"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInflightFixture(t)
			// The response is computed but intentionally never committed.
			started := f.send(tc.q, "forward")
			m := f.stored().Incoming
			if m == nil || m.ID != tc.q.Message.ID || m.Mark.Peer != tc.peer || m.Mark.Sender != tc.q.Message.Sender ||
				m.Mark.T != f.z.now.Unix() || m.Written.IsZero() || m.Expired || m.Panel != nil {
				t.Fatal("wrong pre-handler marker", m)
			}
			f.reopen(false)
			if f.stored().Incoming != nil || len(f.z.history.Events) != 1 || f.z.history.Events[0].Request.Op != "lost-input" {
				t.Fatal("recovery did not consume the marker")
			}
			f.status("ws01", "ws02", 0, true)
			f.reject(zoneInput{Op: "act", ID: started["id"].(string), Answer: "不能重做"})
			got := f.send(zoneInput{Op: "delivery-status"}, "delivery-status")
			if !slices.Equal(got["problems"].([]string), []string{"restarted"}) {
				t.Fatal(got)
			}
			f.verifyDuplicate(tc.q)
			peek := zoneInput{Op: "dispatch-peek"}
			notice := f.send(peek, "notice")
			if notice["kind"] != "restarted" || notice["to"] != "主控" || notice["request"] != "" ||
				!strings.Contains(strings.Join(notice["parts"].([]string), ""), tc.want) {
				t.Fatal(notice)
			}
			f.reopen(true)
			if next := f.send(peek, "notice"); !reflect.DeepEqual(next, notice) {
				t.Fatal(next)
			}
			ack := zoneInput{Op: "ack", ID: notice["id"].(string)}
			f.send(ack, "ack")
			f.reject(ack)
			f.verifyNoNotice()
			f.reopen(true)
			f.verifyDuplicate(tc.q)
			f.verifyNoNotice()
			if got := f.send(zoneInput{Op: "delivery-status"}, "delivery-status"); len(got["problems"].([]string)) != 1 {
				t.Fatal("recovery repeated", got)
			}
		})
	}
}

func TestZoneInflightStoreExpired(t *testing.T) {
	f := newInflightFixture(t)
	q := restartMessage("past", "旧消息")
	f.send(q, "forward")
	rec := f.stored()
	if rec.Incoming == nil {
		t.Fatal("missing interrupted input")
	}
	rec.Incoming.Written = time.Now().UTC().Add(-25 * time.Hour)
	rec.Checksum = rec.checksum()
	if err := f.store.Save("session.json", rec); err != nil {
		t.Fatal(err)
	}
	f.reopen(false)
	if len(f.z.history.Events) != 1 || f.z.history.Events[0].Request.Interrupted == nil || !f.z.history.Events[0].Request.Interrupted.Expired {
		t.Fatal("expiry decision not recorded")
	}
	f.verifyDuplicate(q)
	f.verifyNoNotice()
	f.reopen(true)
	f.verifyDuplicate(q)
	f.verifyNoNotice()
	if got := f.send(zoneInput{Op: "delivery-status"}, "delivery-status"); len(got["problems"].([]string)) != 0 {
		t.Fatal(got)
	}
}

func TestZoneInflightStoreCommitted(t *testing.T) {
	f := newInflightFixture(t)
	q := restartMessage("finished", "请确认普通消息")
	request := f.send(q, "forward")
	if f.stored().Incoming == nil {
		t.Fatal("expected a marker before commit")
	}
	f.reopen(true)
	if f.stored().Incoming != nil {
		t.Fatal("commit left a stale marker")
	}
	f.verifyDuplicate(q)
	f.status("ws01", "ws02", 1, true)
	note := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if note["kind"] != "ack" || note["request"] != request["id"] {
		t.Fatal(note)
	}
	f.send(zoneInput{Op: "ack", ID: note["id"].(string)}, "ack")
	f.send(zoneInput{Op: "act", ID: request["id"].(string), Answer: "确认完毕"}, "completed")
	reply := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if reply["request"] != request["id"] {
		t.Fatal(reply)
	}
	f.send(zoneInput{Op: "ack", ID: reply["id"].(string)}, "ack")
	f.reopen(true)
	f.verifyNoNotice()
	if got := f.send(zoneInput{Op: "delivery-status"}, "delivery-status"); len(got["problems"].([]string)) != 0 {
		t.Fatal(got)
	}
}

func TestZoneInflightStoreDropsWithdrawnReminder(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change zoneInput
	}{
		{"primary changed", controlRoster("新主控", "张三")},
		{"member removed", controlRoster("主控", "李四")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInflightFixture(t)
			f.send(inflightGroupInput(), "forward")
			f.reopen(false)
			n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
			if n["to"] != "主控" || n["kind"] != "restarted" {
				t.Fatal(n)
			}
			f.send(tc.change, "roster")
			f.reject(zoneInput{Op: "ack", ID: n["id"].(string)})
			f.verifyNoNotice()
			f.reopen(true)
			f.verifyNoNotice()
		})
	}
}

func TestZoneInflightStoreNoCommandReplay(t *testing.T) {
	f := newInflightFixture(t)
	q := restartMessage("manual", "/pause")
	if _, err := f.z.event(t.Context(), q); err != nil || f.z.wechat.Mode() != "manual" {
		t.Fatal(err)
	}
	f.reopen(false)
	f.verifyDuplicate(q)
	if f.z.wechat.Mode() != "auto" {
		t.Fatal("replayed interrupted mode change")
	}
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["kind"] != "restarted" || n["to"] != "主控" {
		t.Fatal(n)
	}
	// The recovery itself was committed before the caller delivered
	// anything. A second interruption cannot enqueue another notice.
	f.reopen(false)
	if next := f.send(zoneInput{Op: "dispatch-peek"}, "notice"); !reflect.DeepEqual(n, next) {
		t.Fatal(next)
	}
	f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	f.verifyNoNotice()
}

func TestZoneInflightStoreRejectInvalid(t *testing.T) {
	f := newInflightFixture(t)
	f.send(inflightGroupInput(), "forward")
	good := f.stored()
	if good.Incoming == nil {
		t.Fatal("missing marker")
	}
	// The recovery command belongs only to validated replay.
	f.reject(zoneInput{Op: "lost-input", Interrupted: good.Incoming})
	for _, tc := range []struct {
		name   string
		change func(*savedZones)
	}{
		{"missing time", func(r *savedZones) { r.Incoming.Written = time.Time{} }},
		{"wrong logical time", func(r *savedZones) { r.Incoming.Mark.T++ }},
		{"not a group", func(r *savedZones) { r.Incoming.Mark.Group = false }},
		{"unknown member", func(r *savedZones) { r.Incoming.Mark.Sender = "某人" }},
		{"missing member", func(r *savedZones) { r.Incoming.Mark.Sender = "" }},
		{"expired set before restart", func(r *savedZones) { r.Incoming.Expired = true }},
		{"wrong peer", func(r *savedZones) { r.Incoming.Mark.Peer = "主控" }},
		{"empty id", func(r *savedZones) { r.Incoming.ID = "" }},
		{"long id", func(r *savedZones) { r.Incoming.ID = strings.Repeat("x", 97) }},
		{"invalid preview", func(r *savedZones) { r.Incoming.Mark.Text = strings.Repeat("甲", 21) }},
		{"conflicting fences", func(r *savedZones) { r.Pending = "test-job" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := good
			m := *good.Incoming
			rec.Incoming = &m
			tc.change(&rec)
			rec.Checksum = rec.checksum()
			if err := f.store.Save("session.json", rec); err != nil {
				t.Fatal(err)
			}
			raw, err := f.store.ReadBytes("session.json")
			if err != nil {
				t.Fatal(err)
			}
			bad, err := loadStored(t.Context(), f.store, false)
			if bad != nil {
				bad.close()
				t.Fatal("invalid record was restored")
			}
			if !errors.Is(err, errRestore) {
				t.Fatal(err)
			}
			after, err := f.store.ReadBytes("session.json")
			if err != nil || !bytes.Equal(raw, after) {
				t.Fatal("failed restore changed the store", err)
			}
		})
	}
	if err := f.store.Save("session.json", good); err != nil {
		t.Fatal(err)
	}
	f.reopen(false)
	if note := f.send(zoneInput{Op: "dispatch-peek"}, "notice"); note["to"] != "主控" || note["kind"] != "restarted" {
		t.Fatal(note)
	}
}
