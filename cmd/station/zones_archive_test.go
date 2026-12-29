package main

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"wscompute/wxbridge"
)

func listArchive(f *collectionFlow, folder string) []row {
	f.t.Helper()
	n := len(f.z.history.Events)
	entries := f.send(zoneInput{Op: "archive-list", Mode: folder}, "archive-list")["entries"].([]row)
	if n != len(f.z.history.Events) {
		f.t.Fatal("archive read changed history")
	}
	return entries
}

func TestZoneArchiveOverflow(t *testing.T) {
	f := collectionStart(t, false)
	text := strings.Repeat("测试分段。", 1100) + "尾声🌻"
	id := f.send(collectionMsg("long"), "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Answer: text}, "completed")
	entries := listArchive(f, "outbox")
	if len(entries) != 1 || entries[0]["text"] != nil || entries[0]["to"] != "主控" {
		t.Fatal(entries)
	}
	name := entries[0]["name"].(string)
	read := zoneInput{Op: "archive-read", ID: name}
	n := len(f.z.history.Events)
	if r := f.send(read, read.Op); r["text"] != text || len(f.z.history.Events) != n {
		t.Fatal("not the original text")
	}
	for _, q := range []zoneInput{{Op: read.Op, ID: "../" + name}, {Op: read.Op, ID: name, Mode: "unsent"}, {Op: read.Op}, {Op: read.Op, ID: name, Answer: "x"}, {Op: "archive-list", ID: name}, {Op: "archive-list", Mode: "../"}} {
		f.reject(q)
	}
	reply := f.send(zoneInput{Op: "peek"}, "outbox")
	parts := reply["parts"].([]string)
	if len(parts) != 3 || parts[2] != "[codex 3/3] 答复全文 5503 字，太长，上面是开头部分；全文存在通讯区里（outbox/"+name+"）" {
		t.Fatal(parts[len(parts)-1])
	}

	for _, q := range []zoneInput{read, {Op: "archive-list"}} {
		if browserEvent(q) {
			t.Fatal("archive exposed on browser")
		}
	}
	f.restart()
	if !reflect.DeepEqual(entries, listArchive(f, "outbox")) {
		t.Fatal("archive metadata changed")
	}
	f.confirm(reply)
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	f.reject(read)
	f.send(zoneInput{Op: "link"}, "linked")
	f.restart()
	if r := f.send(read, read.Op); r["text"] != text {
		t.Fatal("replay failed")
	}
	old := f.z.archive.records[0].item
	f.send(controlRoster("替代"), "roster")
	f.reject(read)
	if _, err := f.z.archive.disk.Read(old.Store, old.Folder, old.Name); err == nil {
		t.Fatal("unlinked file readable")
	}
	f.send(controlRoster("主控"), "roster")
	f.restart()
	f.reject(read)
}

func TestZoneArchiveUnsentPrune(t *testing.T) {
	f := collectionStart(t, false)
	_, reply := f.pending(f.z.work, f.z.comm, "保留一条")
	q := deliveryObservation(reply, 0, wxbridge.ChatEvidence{Title: "错了"})
	expectDrain(f, q, "retry", false, 0)
	expectDrain(f, q, "failed", true, 0)
	rows := listArchive(f, "unsent")
	if len(rows) != 1 || rows[0]["id"] != q.ID {
		t.Fatal(rows)
	}
	read := zoneInput{Op: "archive-read", ID: rows[0]["name"].(string)}
	deliveryIssue(f, "unsent/"+read.ID)
	if len(f.z.delivery.unsent) != 0 {
		t.Fatal("v7 retained duplicate text in memory")
	}
	if r := f.send(read, read.Op); r["text"] != reply["parts"].([]string)[0] {
		t.Fatal(r)
	}
	f.send(zoneInput{Op: "advance", Mode: "offline", Days: 30}, "advanced")
	if h := f.view("主控")["housekeeping"].(row); h["dropped"] != 0 {
		t.Fatal(h)
	}
	if len(listArchive(f, "")) != 1 {
		t.Fatal("removed at exact lifetime")
	}
	f.restart()
	f.send(zoneInput{Op: "advance", Seconds: 3600}, "flushed")
	if h := f.view("项目组(3)")["housekeeping"].(row); h["dropped"] != 1 {
		t.Fatal(h)
	}
	f.restart()
	f.reject(read)
	f.reject(zoneInput{Op: "unsent", ID: q.ID})
	if len(f.z.archive.disk.Entries()) != 0 {
		t.Fatal("expired file remained")
	}
}

func TestZoneArchiveHeld(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(collectionMsg("blocked"), "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Answer: "密码为四个汉字"}, "completed")
	rows := listArchive(f, "held")
	if len(rows) != 1 || f.send(zoneInput{Op: "archive-read", ID: rows[0]["name"].(string)}, "archive-read")["text"] != heldMarker {
		t.Fatal(rows)
	}
	f.reject(zoneInput{Op: "checkpoint"})
	if s := f.send(zoneInput{Op: "peek"}, "outbox")["parts"].([]string)[0]; strings.Contains(s, "四个汉字") {
		t.Fatal("held text escaped")
	}
}

func TestZoneArchivePerStoreLimit(t *testing.T) {
	f := collectionStart(t, false)
	for i := 0; i < 201; i++ {
		f.z.archiveText("outbox", archiveRecord{peer: "主控"}, "A")
	}
	f.z.archiveText("outbox", archiveRecord{peer: "乙"}, "B")
	f.z.archiveText("unsent", archiveRecord{peer: "主控"}, "C")
	first := f.z.archive.records[0].item
	f.z.housekeep(row{}, nil)
	if len(f.z.archive.disk.Entries()) != 202 || len(f.z.archive.records) != 202 {
		t.Fatal("cross-folder loss")
	}
	if _, err := f.z.archive.disk.Read(first.Store, first.Folder, first.Name); err == nil {
		t.Fatal("oldest file not pruned")
	}
	f.z.now = f.z.now.Add(31 * 24 * time.Hour)
	f.z.housekeep(row{}, nil)
	if len(f.z.archive.records) != 0 || len(f.z.archive.disk.Entries()) != 0 {
		t.Fatal("archive not expired")
	}
}
