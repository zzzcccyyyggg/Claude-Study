package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"wscompute/workspace"
	"wscompute/wxbridge"
)

func TestBridgeStatusFileEnvelope(t *testing.T) {
	f := collectionStart(t, false)
	z := f.z
	now := z.now.Unix()
	want := row{
		"version": "D5", "state": "starting", "updatedAt": now, "why": nil,
		"lastIn": nil, "lastOut": nil, "current": "claude",
		"queued": map[string]int{"1-claude": 0, "1-codex": 0, "2-claude": 0, "2-codex": 0},
		"sendq":  0, "notes": []string{}, "contacts": 1, "groups": 1,
		"contactsBad": false, "manual": false, "timing": nil,
	}
	if got := z.bridgeStatusFile(); !reflect.DeepEqual(got, want) {
		t.Fatalf("new route: %#v", got)
	}
	if z.loop.status != nil || z.loop.serial != 0 || !z.now.Equal(z.history.Epoch) || len(z.history.Events) != 0 {
		t.Fatal("writing snapshot advanced event loop")
	}
	f.view("主控", "历史")
	cached := f.send(zoneInput{Op: "bridge-status"}, "bridge-status")
	f.send(assistMessage("one", "合成任务"), "forward")
	f.send(zoneInput{Op: "message", Message: &wxbridge.Event{Title: "项目组(3)", Side: "L", Sender: "张三", ID: "two", Text: "@助手 待办"}}, "forward")
	z.loop.current = "项目组"
	z.delivery.problems = []string{"contacts-bad", "disk-low", "send-failed", "disk-low"}
	seconds := int64(0)
	z.delivery.timing = &wxbridge.Timing{Read: &seconds, Ack: 2, At: now}
	before := len(z.history.Events)
	got := z.bridgeStatusFile()
	want["state"], want["current"], want["lastIn"] = "running", "codex", now
	want["queued"] = map[string]int{"1-claude": 1, "1-codex": 0, "2-claude": 0, "2-codex": 1}
	want["sendq"] = 2
	want["notes"] = []string{"disk-low", "send-failed", "disk-low"}
	want["timing"] = row{"read": int64(0), "ack": int64(2), "at": now}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("live snapshot: %#v", got)
	}
	if !reflect.DeepEqual(cached, f.send(zoneInput{Op: "bridge-status"}, "bridge-status")) || len(z.history.Events) != before || len(z.queue.Pending()) != 2 {
		t.Fatal("snapshot touched cached status, history or queue")
	}
	got["queued"].(map[string]int)["1-claude"] = 91
	got["notes"].([]string)[0] = "changed"
	got["timing"].(row)["read"] = int64(8)
	if !reflect.DeepEqual(z.bridgeStatusFile(), want) {
		t.Fatal("snapshot aliases bridge state")
	}

	store, err := wxbridge.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Save("status.json", z.bridgeStatusFile()); err != nil {
		t.Fatal(err)
	}
	var raw json.RawMessage
	if err := store.Load("status.json", &raw); err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"主控", "项目组", "张三", "合成任务", "待办", "updated_at", "action", "contacts_bad", "ws01", "ws02"} {
		if strings.Contains(string(raw), word) {
			t.Fatal("unexpected field or label", word)
		}
	}
	parsed, err := z.manager.WXBridgeStatus(z.comm, raw, now+7)
	if err != nil || parsed.State != "running" || parsed.Why != nil || parsed.Age == nil || *parsed.Age != 7 ||
		parsed.Contacts == nil || *parsed.Contacts != 1 || parsed.Groups == nil || *parsed.Groups != 1 ||
		parsed.Manual == nil || *parsed.Manual || len(raw) > workspace.BridgeStatusLimit {
		t.Fatal(parsed, err)
	}
}

func TestBridgeStatusFileControlAndCounts(t *testing.T) {
	f := collectionStart(t, false)
	f.send(controlRoster("主控"), "roster")
	z := f.z
	f.send(collectionMsg("first"), "forward")
	f.tick(bridgeTickInput{Window: "logged-out"})
	if !z.wechat.SetMode("manual", 1) {
		t.Fatal("pause")
	}
	got := z.bridgeStatusFile()
	if got["manual"] != true || got["state"] != "logged-out" || got["current"] != "codex" ||
		!reflect.DeepEqual(got["queued"], map[string]int{"claude": 0, "codex": 1}) {
		t.Fatal(got)
	}
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	f.tick(bridgeTickInput{ElapsedMS: 10000})
	got = z.bridgeStatusFile()
	if got["state"] != "paused" || got["why"] != "no-orca" || got["current"] != nil || !reflect.DeepEqual(got["queued"], map[string]int{}) {
		t.Fatal(got)
	}
	if !z.wechat.SetMode("auto", 2) {
		t.Fatal("resume")
	}
	f.tick(bridgeTickInput{})
	if got = z.bridgeStatusFile(); got["state"] != "not-ready" || got["why"] != "no-orca" || got["manual"] != false {
		t.Fatal(got)
	}
	f.send(zoneInput{Op: "link"}, "linked")
	if got = z.bridgeStatusFile(); got["why"] != "no-orca" {
		t.Fatal("premature grant on relink", got)
	}
	f.tick(bridgeTickInput{ElapsedMS: 30000})
	f.tick(bridgeTickInput{})
	if got = z.bridgeStatusFile(); got["state"] != "running" || got["why"] != nil || got["queued"].(map[string]int)["codex"] != 1 {
		t.Fatal("existing queue was lost", got)
	}
}

func TestBridgeStatusFileAllocationAndReplay(t *testing.T) {
	f := collectionStart(t, true)
	f.create(`{"name":"工作甲"}`, "ws01")
	f.create(`{"name":"通讯甲","role":"comm","target":"ws01"}`, "ws02")
	f.send(collectionMsg("a"), "forward")
	first := f.z.bridgeStatusFile()
	if first["current"] != "codex" || first["queued"].(map[string]int)["codex"] != 1 {
		t.Fatal(first)
	}
	f.panel("POST", "/ws02/stop", "", 200)
	paused := f.z.bridgeStatusFile()
	if paused["state"] != "off" {
		t.Fatal(paused)
	}
	f.create(`{"name":"工作乙"}`, "ws03")
	f.create(`{"name":"通讯乙","role":"comm","target":"ws03"}`, "ws04")
	second := f.z.bridgeStatusFile()
	if second["current"] != "claude" || second["lastIn"] != nil || second["sendq"] != 0 ||
		second["queued"].(map[string]int)["codex"] != 0 {
		t.Fatal(second)
	}
	f.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
	f.restart()
	if got := f.z.bridgeStatusFile(); !reflect.DeepEqual(got, paused) {
		t.Fatal("first route changed", got, paused)
	}
	f.send(zoneInput{Op: "use-comm", ID: "ws04"}, "using")
	if got := f.z.bridgeStatusFile(); !reflect.DeepEqual(got, second) {
		t.Fatal("second route changed", got, second)
	}
}

func TestBridgeStatusFileIdle(t *testing.T) {
	if got := collectionStart(t, true).z.bridgeStatusFile(); got["state"] != "off" || got["why"] != nil {
		t.Fatal(got)
	}
	f := collectionStart(t, false)
	z := f.z
	b, err := wxbridge.New(wxbridge.Config{Mode: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	z.wechat = b
	z.dispatch.lastIn = z.now
	z.noteProblem("send-failed")
	got := z.bridgeStatusFile()
	if got["why"] != "no-peers" || got["state"] != "not-ready" || got["manual"] != true ||
		got["queued"] != 0 || got["lastIn"] != nil || got["current"] != nil ||
		!reflect.DeepEqual(got["notes"], []string{}) {
		t.Fatal(got)
	}
	// A missing timestamp and 1970-01-01T00:00:00Z are different values.
	if bridgeFileUnix(time.Unix(0, 0)) != int64(0) || bridgeFileUnix(time.Time{}) != nil {
		t.Fatal("lost epoch distinction")
	}
}
