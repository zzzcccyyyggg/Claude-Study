package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

func fileLinkFault(f *collectionFlow, op, fault string, changed bool) {
	f.t.Helper()
	q := zoneFileLinkInput(op)
	q.Admin.Payload = json.RawMessage(`{"fault":"` + fault + `"}`)
	before := len(f.z.history.Events)
	msg := "规则没有加上"
	if op == "remove" {
		msg = "规则没有删干净"
		if fault == "cleanup" {
			msg = "规则已经撤掉，但目标上的钥匙没有删干净"
		}
	}
	want := adminFailure(6, "文件互传通道", msg)
	if changed {
		want["changed"] = true
		before++
	}
	if got := f.send(q, "admin"); !reflect.DeepEqual(want, got) || len(f.z.history.Events) != before {
		f.t.Fatalf("failure %v expected %v; want %d events, got %d", got, want, before, len(f.z.history.Events))
	}
}

func TestZoneFileLinkFaultReplay(t *testing.T) {
	f := collectionStart(t, false)
	const c = "ws02"
	const w = "ws01"
	check := func(enabled, keyed bool) {
		t.Helper()
		got, _ := f.z.manager.Get(c)
		if *got.Xfer != (workspace.Xfer{Enabled: enabled, Keyed: keyed}) || (f.z.manager.AuthorizeFiles(c, w) == nil) != keyed || f.z.manager.Authorize(c, w) != nil {
			t.Fatal(got)
		}
	}
	fileLinkFault(f, "add", "reconcile", false)
	check(true, true)
	fileLinkFault(f, "remove", "reconcile", true)
	check(false, false)
	f.restart()
	check(false, false)
	fileLinkFault(f, "remove", "cleanup", false)
	fileLinkFault(f, "add", "reconcile", false)
	check(false, false)
	checkZoneFileLink(f, "add", true, false)
	fileLinkFault(f, "add", "reconcile", false)
	f.restart()
	check(true, false)
	checkZoneFileLink(f, "key", true, true)
	fileLinkFault(f, "remove", "cleanup", true)
	check(false, false)
	f.restart()
	check(false, false)
	q := zoneFileLinkInput("remove")
	q.Admin.Payload = json.RawMessage(`{"fault":"reconcile","other":true}`)
	n := len(f.z.history.Events)
	if r := f.send(q, "admin"); r["code"] != 2 || r["ok"] != false || len(f.z.history.Events) != n {
		t.Fatal(r)
	}
	checkZoneFileLink(f, "add", true, false)
	checkZoneFileLink(f, "key", true, true)
	f.restart()
	check(true, true)
}

func TestZoneFileLinkFaultStore(t *testing.T) {
	// Reopen the durable session for each operation. Failed add must not
	// create a new event, while a failed removal can still revoke a grant.
	dir := filepath.Join(t.TempDir(), "session")
	call := func(op, fault string) row {
		t.Helper()
		q := zoneFileLinkInput(op)
		if fault != "" {
			q.Admin.Payload = json.RawMessage(`{"fault":"` + fault + `"}`)
		}
		replies, err := invokeStoreCLI(t, []string{"-offline-zones-store", dir}, q)
		if err != nil || len(replies) != 1 || replies[0]["action"] != "admin" {
			t.Fatal(err, replies)
		}
		return replies[0]
	}
	saved := func() []byte {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, "session.json"))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if r := call("add", ""); r["ok"] != true {
		t.Fatal(r)
	}
	first := saved()
	if r := call("add", "reconcile"); r["code"] != float64(6) || r["changed"] != nil || !bytes.Equal(saved(), first) {
		t.Fatal(r)
	}
	if r := call("remove", "cleanup"); r["code"] != float64(6) || r["changed"] != true || bytes.Equal(saved(), first) {
		t.Fatal(r)
	}
	revoked := saved()
	if r := call("key", ""); r["code"] != float64(3) || !bytes.Equal(saved(), revoked) {
		t.Fatal(r)
	}
	if r := call("add", "reconcile"); r["code"] != float64(6) || !bytes.Equal(saved(), revoked) {
		t.Fatal(r)
	}
	if r := call("remove", "reconcile"); r["code"] != float64(6) || r["changed"] != nil || !bytes.Equal(saved(), revoked) {
		t.Fatal(r)
	}
	if r := call("add", ""); r["ok"] != true {
		t.Fatal(r)
	}
	if r := call("key", ""); r["ok"] != true {
		t.Fatal(r)
	}
	if r := call("remove", "reconcile"); r["changed"] != true {
		t.Fatal(r)
	}
	if r := call("key", ""); r["code"] != float64(3) {
		t.Fatal(r)
	}
}

func TestZoneFileLinkFaultJournalIntegrity(t *testing.T) {
	f := collectionStart(t, false)
	fileLinkFault(f, "remove", "cleanup", true)
	f.restart()
	old := f.z.history.Events[0]
	// A changed error is a transition. Both its effect and exact result
	// must survive validation regardless of the retained grant flags.
	for _, mutate := range []func(*zoneRecord){
		func(r *zoneRecord) { r.Revision = 17 },
		func(r *zoneRecord) { r.Result[0] ^= 1 },
		func(r *zoneRecord) { r.Request = zoneFileLinkInput("remove") },
		func(r *zoneRecord) {
			r.Request = zoneFileLinkInput("remove")
			r.Request.Admin.Payload = json.RawMessage(`{"fault":"reconcile"}`)
		},
		func(r *zoneRecord) {
			r.Request = zoneFileLinkInput("key")
			r.Request.Admin.Payload = json.RawMessage(`{"fault":"cleanup"}`)
		},
	} {
		r := old
		mutate(&r)
		f.z.history.Events[0] = r
		saved := f.send(zoneInput{Op: "checkpoint"}, "checkpoint")["snapshot"].([]byte)
		if z, e := restoreZones(t.Context(), saved); e == nil {
			z.close()
			t.Fatal("accepted modified fault")
		}
	}
	f.z.history.Events[0] = old
	f.restart()
}

func TestZoneFileLinkFaultClaim(t *testing.T) {
	f := deferredFlow(t)
	const name = "原回合.zip"
	d := deferredZIP(f, "claude", "说明.txt", "核对字节")
	data := d.download(f, name)
	f.send(assistCommand(d.id, "归档完毕。"), "assistant")
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	peek := zoneInput{Op: "dispatch-peek"}
	before := f.send(peek, "outbox")
	ack := zoneInput{Op: "ack", ID: before["id"].(string)}
	fileLinkFault(f, "remove", "cleanup", true)
	f.reject(peek)
	f.reject(ack)
	f.restart()
	f.reject(peek)
	f.reject(ack)
	fileLinkFault(f, "add", "reconcile", false)
	f.reject(peek)
	checkZoneFileLink(f, "add", true, false)
	f.restart()
	f.reject(ack)
	f.reject(peek)
	checkZoneFileLink(f, "key", true, true)
	after := f.send(peek, "outbox")
	if !reflect.DeepEqual(before, after) || len(f.z.slots) != 0 {
		t.Fatal("changed or reran the original output")
	}
	f.send(ack, "ack")
	wrong := dispatchMsg("other", "/取 "+name)
	wrong.Message.Title = "乙方"
	if v := f.send(wrong, "reply"); v["attachment"] != nil {
		t.Fatal(v)
	}
	got := f.send(dispatchMsg("first", "/取 "+name), "reply")
	attached, ok := got["attachment"].(*labFile)
	if !ok || attached.Name != name || !bytes.Equal(attached.Data, data) {
		t.Fatal("output bytes changed")
	}
	verify := zoneInput{Op: "verify-delivery", ID: got["receipt"].(string), Delivery: []wxbridge.ChatEvidence{{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}}}}}
	fileLinkFault(f, "remove", "reconcile", true)
	f.reject(verify)
	f.restart()
	f.reject(verify)
	checkZoneFileLink(f, "add", true, false)
	f.reject(verify)
	checkZoneFileLink(f, "key", true, true)
	f.send(verify, "ack")
	f.restart()
	f.reject(verify)
	if v := f.send(dispatchMsg("duplicate", "/取 "+name), "reply"); v["attachment"] != nil {
		t.Fatal(v)
	}
}
