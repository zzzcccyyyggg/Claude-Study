package main

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"wscompute/workspace"
	"wscompute/wxbridge"
)

// Exercise the same event entry point for replayable actions and live
// actions. Every message and answer is an in-memory fixture.
type collectionFlow struct {
	t *testing.T
	z *zoneSession
}

func collectionStart(t *testing.T, empty bool) *collectionFlow {
	t.Helper()
	var z *zoneSession
	if empty {
		z = newZoneHost(workspace.New())
	} else {
		var e error
		z, e = newZones()
		if e != nil {
			t.Fatal(e)
		}
	}
	t.Cleanup(z.close)
	z.now = time.Unix(1700000000, 0).UTC()
	z.history = &zoneHistory{Version: 1, Epoch: z.now, Empty: empty}
	return &collectionFlow{t, z}
}
func (f *collectionFlow) send(q zoneInput, want string) row {
	f.t.Helper()
	r, e := f.z.event(f.t.Context(), q)
	if e != nil || r["action"] != want {
		f.t.Fatalf("%s expected %s, got %v %v", q.Op, want, r, e)
	}
	return r
}
func (f *collectionFlow) reject(q zoneInput) {
	f.t.Helper()
	if r, e := f.z.event(f.t.Context(), q); e == nil || r != nil {
		f.t.Fatalf("%s unexpectedly accepted %v", q.Op, r)
	}
}
func (f *collectionFlow) panel(method, suffix, body string, status int) row {
	f.t.Helper()
	a := &panelRequest{Method: method, Path: "/api/workspaces" + suffix}
	if body != "" {
		a.Body = json.RawMessage(body)
	}
	r := f.send(zoneInput{Op: "panel-api", API: a}, "panel-api")
	if r["status"] != status || r["ok"] != (status < 300) {
		f.t.Fatalf("panel %s %s expected %d, got %#v", method, suffix, status, r)
	}
	return r
}
func (f *collectionFlow) create(body, id string) row {
	f.t.Helper()
	r := f.panel("POST", "", body, 202)
	data := r["data"].(row)
	if data["id"] != id || data["state"] != "running" || data["setupVersion"] != 1 || len(data["setupMissing"].([]string)) != 0 {
		f.t.Fatalf("creation incomplete %#v", r)
	}
	return data
}
func (f *collectionFlow) detail(id string) row {
	f.t.Helper()
	return f.panel("GET", "/"+id, "", 200)["data"].(row)
}
func (f *collectionFlow) restart() {
	f.t.Helper()
	snapshot := f.send(zoneInput{Op: "checkpoint"}, "checkpoint")["snapshot"].([]byte)
	restored, e := restoreZones(f.t.Context(), snapshot)
	if e != nil {
		f.t.Fatalf("replay failed after %d events: %v", len(f.z.history.Events), e)
	}
	f.t.Cleanup(restored.close)
	if !reflect.DeepEqual(f.z.manager.List(), restored.manager.List()) || !reflect.DeepEqual(f.z.names, restored.names) || f.z.comm != restored.comm || f.z.work != restored.work || f.z.serial != restored.serial || len(f.z.routes) != len(restored.routes) {
		f.t.Fatalf("restored wrong allocations or selection: %v %q vs %v %q", f.z.names, f.z.comm, restored.names, restored.comm)
	}
	f.z = restored
}
func (f *collectionFlow) status(work, comm string, pending int, linked bool) {
	f.t.Helper()
	s := f.send(zoneInput{Op: "status"}, "status")
	if s["work"] != work || s["comm"] != comm || s["pending"] != pending || s["linked"] != linked {
		f.t.Fatal(s)
	}
}
func collectionMsg(id string) zoneInput {
	return zoneInput{Op: "message", Message: &wxbridge.Event{ID: id, Title: "主控", Side: "L", Text: "@codex 确认任务"}}
}
func (f *collectionFlow) pending(work, comm, answer string) (row, row) {
	f.t.Helper()
	// Reuse the same observed chat ID across allocations deliberately.
	msg := f.send(collectionMsg("same-chat-id"), "forward")
	if msg["work"] != work || msg["comm"] != comm || msg["position"] != 1 {
		f.t.Fatal(msg)
	}
	requestID := msg["id"].(string)
	f.send(zoneInput{Op: "act", ID: requestID, Answer: answer}, "completed")
	reply := f.send(zoneInput{Op: "peek"}, "outbox")
	if reply["request"] != requestID || reply["to"] != "主控" || !slices.Equal(reply["parts"].([]string), []string{"[codex] " + answer}) {
		f.t.Fatal(reply)
	}
	return msg, reply
}
func (f *collectionFlow) confirm(reply row) {
	f.t.Helper()
	if got := f.send(zoneInput{Op: "peek"}, "outbox"); !reflect.DeepEqual(reply, got) {
		f.t.Fatalf("reply changed %v -> %v", reply, got)
	}
	ack := zoneInput{Op: "ack", ID: reply["id"].(string)}
	f.send(ack, "ack")
	f.reject(ack)
	f.reject(zoneInput{Op: "peek"})
}

func TestZonesCollectionFromEmpty(t *testing.T) {
	f := collectionStart(t, true)
	f.status("", "", 0, false)
	f.reject(collectionMsg("none"))
	f.reject(zoneInput{Op: "use-comm", ID: "ws08"})
	if got := f.panel("GET", "", "", 200)["data"].([]row); len(got) != 0 {
		t.Fatal(got)
	}
	f.panel("POST", "", `{"name":"缺少目标","role":"comm"}`, 400)
	f.panel("POST", "", `{"name":"目标不存在","role":"comm","target":"ws08"}`, 409)
	f.panel("POST", "", `{"name":"无效","unexpected":1}`, 400)
	if len(f.z.history.Events) != 0 {
		t.Fatal("failure or query consumed an event")
	}
	f.restart()
	work := f.create(`{"name":"甲工作区","cpus":1,"memoryMB":2048}`, "ws01")
	if work["name"] != "甲工作区" || work["role"] != "work" || work["cpus"] != 1 || work["memoryMB"] != 2048 || len(work["agents"].([]workspace.AgentStatus)) != 4 {
		t.Fatal(work)
	}
	f.status("", "", 0, false)
	f.reject(zoneInput{Op: "use-comm", ID: "ws01"})
	comm := f.create(`{"name":"甲通讯区","role":"comm","target":"ws01","orcalink":false}`, "ws02")
	if comm["target"] != "ws01" || comm["contact"] != "主控" || comm["agents"] != nil {
		t.Fatal(comm)
	}
	f.status("ws01", "ws02", 0, false)
	f.send(collectionMsg("blocked"), "drop")
	f.panel("POST", "/ws02/agents", `{"action":"check","agent":"all"}`, 409)
	f.panel("POST", "/ws02/orcalink", `{"on":true}`, 200)
	f.panel("POST", "/ws02/filelink", `{"on":true}`, 200)
	f.status("ws01", "ws02", 0, true)
	list := f.panel("GET", "", "", 200)["data"].([]row)
	if len(list) != 2 || !slices.Equal(list[0]["linkedFrom"].([]string), []string{"ws02"}) || !slices.Equal(list[0]["xferFrom"].([]string), []string{"ws02"}) || list[1]["id"] != "ws02" {
		t.Fatal(list)
	}
	if r := f.panel("POST", "", `{"name":"超限","role":"comm","target":"ws01"}`, 409); r["completed"] != 0 || len(f.z.manager.List()) != 2 {
		t.Fatal(r)
	}
	_, reply := f.pending("ws01", "ws02", "初次答复")
	f.restart()
	f.status("ws01", "ws02", 1, true)
	f.confirm(reply)
	f.status("ws01", "ws02", 0, true)
}

func TestZonesCollectionSwitchAndConfirm(t *testing.T) {
	f := collectionStart(t, true)
	f.create(`{"name":"工作甲"}`, "ws01")
	f.create(`{"name":"通讯甲","role":"comm","target":"ws01"}`, "ws02")
	m1, r1 := f.pending("ws01", "ws02", "甲的答复")
	f.panel("POST", "/ws02/stop", "", 200)
	f.status("ws01", "ws02", 1, false)
	f.reject(zoneInput{Op: "ack", ID: r1["id"].(string)})
	f.create(`{"name":"工作乙"}`, "ws03")
	f.create(`{"name":"通讯乙","role":"comm","target":"ws03"}`, "ws04")
	f.status("ws03", "ws04", 0, true)
	m2, r2 := f.pending("ws03", "ws04", "乙的答复")
	if m1["id"] == m2["id"] || m1["session"] == m2["session"] || r1["id"] == r2["id"] {
		t.Fatal("allocation identifiers collided")
	}
	f.reject(zoneInput{Op: "ack", ID: r1["id"].(string)})
	f.reject(zoneInput{Op: "act", ID: m1["id"].(string), Answer: "不得转给乙"})
	f.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
	f.status("ws01", "ws02", 1, false)
	f.reject(zoneInput{Op: "peek"})
	f.send(zoneInput{Op: "use-comm", ID: "ws04"}, "using")
	f.status("ws03", "ws04", 1, true)
	f.panel("POST", "/ws02/start", "", 409)
	f.status("ws03", "ws04", 1, true)
	f.panel("POST", "/ws04/stop", "", 200)
	f.panel("POST", "/ws02/start", "", 200)
	f.restart()
	f.status("ws01", "ws02", 1, true)
	f.reject(zoneInput{Op: "ack", ID: r2["id"].(string)})
	f.confirm(r1)
	f.panel("POST", "/ws02/stop", "", 200)
	f.panel("POST", "/ws04/start", "", 200)
	f.send(zoneInput{Op: "recover"}, "recovered")
	f.restart()
	f.status("ws03", "ws04", 1, true)
	f.confirm(r2)
	f.status("ws03", "ws04", 0, true)
}

func TestZonesCollectionRetireAndReuse(t *testing.T) {
	f := collectionStart(t, true)
	f.create(`{"name":"工作原"}`, "ws01")
	f.create(`{"name":"通讯原","role":"comm","target":"ws01"}`, "ws02")
	original, reply := f.pending("ws01", "ws02", "旧答复")
	waiting := f.send(collectionMsg("waiting"), "forward")
	f.panel("POST", "/ws02/destroy", `{"name":"错误名称","deleteHome":true}`, 400)
	f.status("ws01", "ws02", 2, true)
	f.panel("POST", "/ws02/destroy", `{"name":"通讯原","deleteHome":false}`, 200)
	f.status("", "", 0, false)
	retained := f.detail("ws02")
	if retained["name"] != "通讯原" || retained["homeKept"] != true || retained["state"] != "destroyed" || len(f.z.routes) != 0 {
		t.Fatal(retained)
	}
	f.reject(zoneInput{Op: "use-comm", ID: "ws02"})
	f.create(`{"name":"保留期间"}`, "ws03")
	f.restart()
	f.panel("POST", "/ws02/destroy", `{"name":"通讯原","deleteHome":true}`, 200)
	f.panel("GET", "/ws02", "", 404)
	f.create(`{"name":"通讯新","role":"comm","target":"ws01"}`, "ws02")
	f.restart()
	f.status("ws01", "ws02", 0, true)
	f.reject(zoneInput{Op: "peek"})
	newMsg, newReply := f.pending("ws01", "ws02", "新答复")
	current := f.send(collectionMsg("waiting"), "forward")
	if newMsg["session"] == original["session"] || newMsg["id"] == original["id"] || newReply["id"] == reply["id"] || current["id"] == waiting["id"] {
		t.Fatal("request identifiers reused")
	}
	f.reject(zoneInput{Op: "ack", ID: reply["id"].(string)})
	f.reject(zoneInput{Op: "act", ID: waiting["id"].(string), Answer: "旧工作不得执行"})
	f.confirm(newReply)
	f.status("ws01", "ws02", 1, true)
	// Retiring the work end also invalidates the route and its unprocessed
	// message, even if a replacement reuses the same work number.
	f.panel("POST", "/ws01/destroy", `{"name":"工作原","deleteHome":true}`, 200)
	f.status("", "", 0, false)
	f.create(`{"name":"工作新"}`, "ws01")
	f.reject(zoneInput{Op: "use-comm", ID: "ws02"})
	f.panel("POST", "/ws02/orcalink", `{"on":true}`, 409)
	f.restart()
	if f.detail("ws02")["targetValid"] != false || f.z.manager.ValidTarget("ws02") || len(f.z.routes) != 0 || len(f.detail("ws01")["linkedFrom"].([]string)) != 0 {
		t.Fatal("dangling communication target rebound")
	}
	f.panel("POST", "/ws02/destroy", `{"name":"通讯新","deleteHome":true}`, 200)
	f.create(`{"name":"通讯三","role":"comm","target":"ws01"}`, "ws02")
	next := f.send(collectionMsg("waiting"), "forward")
	f.reject(zoneInput{Op: "act", ID: current["id"].(string), Answer: "禁止错投"})
	f.send(zoneInput{Op: "act", ID: next["id"].(string), Answer: "重新受理"}, "completed")
	f.restart()
	if r := f.send(zoneInput{Op: "peek"}, "outbox"); r["request"] != next["id"] || !slices.Equal(r["parts"].([]string), []string{"[codex] 重新受理"}) {
		t.Fatal(r)
	}
}

func TestZonesCollectionSetupFailureReplay(t *testing.T) {
	// Also verify old checkpoints whose initial state has a default pair.
	f := collectionStart(t, false)
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"附加工作"}`, "ws03")
	f.create(`{"name":"附加通讯","role":"comm","target":"ws03"}`, "ws04")
	_, reply := f.pending("ws03", "ws04", "等待重启")
	f.panel("POST", "/ws03/setup", "", 409)
	f.panel("POST", "/ws03/stop", "", 200)
	setup := func(payload string) row {
		t.Helper()
		return f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"setup", "ws03"}, Payload: json.RawMessage(payload)}}, "admin")
	}
	n := len(f.z.history.Events)
	if got := setup(`{"osFailed":true}`); got["code"] != 3 || got["changed"] == true || len(f.z.history.Events) != n {
		t.Fatal(got)
	}
	if got := setup(`{"isolationFailed":true}`); got["code"] != 6 || got["changed"] != true || got["step"] != "网络隔离" || len(f.z.history.Events) != n+1 {
		t.Fatal(got)
	}
	f.reject(zoneInput{Op: "ack", ID: reply["id"].(string)})
	f.restart()
	failed := f.detail("ws03")
	step, ok := failed["failedStep"].(*string)
	if failed["state"] != "failed" || !ok || step == nil || *step != "网络隔离" || failed["setupVersion"] != 1 {
		t.Fatal(failed)
	}
	if got := setup(`{"exitCode":103}`); got["ok"] != true {
		t.Fatal(got)
	}
	f.restart()
	if d := f.detail("ws03"); d["state"] != "stopped" || !slices.Equal(d["setupMissing"].([]string), []string{"codex", "claude"}) {
		t.Fatal(d)
	}
	f.panel("POST", "/ws03/agents", `{"action":"check","agent":"all"}`, 200)
	f.panel("POST", "/ws03/agents", `{"action":"uninstall","agent":"claude"}`, 200)
	f.panel("POST", "/ws03/agents", `{"action":"update","agent":"codex"}`, 200)
	f.panel("POST", "/ws03/repair-agents", "", 200)
	if d := f.detail("ws03"); len(d["setupMissing"].([]string)) != 0 || d["agents"].([]workspace.AgentStatus)[1].State != "absent" {
		t.Fatal(d)
	}
	f.panel("POST", "/ws03/agents", `{"action":"install","agent":"claude"}`, 200)
	f.panel("POST", "/ws03/start", "", 200)
	f.restart()
	f.status("ws03", "ws04", 1, true)
	f.confirm(reply)
	f.panel("POST", "/ws04/stop", "", 200)
	f.panel("POST", "/ws02/start", "", 200)
	f.status("ws01", "ws02", 0, true)
	f.restart()
	f.status("ws01", "ws02", 0, true)
}

func TestZonesCollectionSharedWork(t *testing.T) {
	// Both communication areas can reach the same work area, but their
	// recipient permissions, conversations and acknowledgements stay separate.
	z := newZoneHost(workspace.NewWithLimits(workspace.Limits{MaxShared: 2}))
	t.Cleanup(z.close)
	z.now = time.Unix(1700000000, 0).UTC()
	f := &collectionFlow{t, z}
	f.create(`{"name":"共享工作"}`, "ws01")
	f.create(`{"name":"甲通讯","role":"comm","target":"ws01"}`, "ws02")
	m1, r1 := f.pending("ws01", "ws02", "甲的消息")
	f.create(`{"name":"乙通讯","role":"comm","target":"ws01"}`, "ws03")
	m2, r2 := f.pending("ws01", "ws03", "乙的消息")
	if m1["session"] == m2["session"] || m1["id"] == m2["id"] || r1["id"] == r2["id"] {
		t.Fatal("shared work mixed communication receipts")
	}
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	f.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
	if s := f.send(zoneInput{Op: "zone-status", Zone: "work"}, "zone-status"); s["station_mode"] != "multi" {
		t.Errorf("stale shared station mode %#v", s)
	}
	f.reject(zoneInput{Op: "ack", ID: r2["id"].(string)})
	f.send(zoneInput{Op: "use-comm", ID: "ws03"}, "using")
	for _, body := range []string{`{"contacts":[{"name":"替补"}]}`, `{"contacts":[{"name":"主控"}]}`} {
		r := f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"set-contacts", "ws02"}, Payload: json.RawMessage(body)}}, "admin")
		if r["ok"] != true {
			t.Fatal(r)
		}
		f.status("ws01", "ws03", 1, true)
	}
	f.confirm(r2)
	f.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
	f.status("ws01", "ws02", 0, true)
	f.reject(zoneInput{Op: "peek"})
	f.reject(zoneInput{Op: "ack", ID: r1["id"].(string)})
	f.send(collectionMsg("new-in-comm-a"), "forward")
	f.panel("POST", "/ws01/destroy", `{"name":"共享工作","deleteHome":true}`, 200)
	f.status("", "", 0, false)
	if len(f.z.routes) != 0 {
		t.Fatal("not all dependent routes retired")
	}
}
