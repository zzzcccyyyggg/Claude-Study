package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

func vmRouteFlow(t *testing.T, enable bool) *collectionFlow {
	t.Helper()
	z, err := newZonesMode(enable)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(z.close)
	z.now = time.Unix(1700000000, 0).UTC()
	f := &collectionFlow{t, z}
	f.send(turnsRoster("主控", "乙方"), "roster")
	return f
}

type vmRouteFixture struct {
	id, peer, name, text string
}

func enqueueVMFile(f *collectionFlow, key, peer, text string) vmRouteFixture {
	f.t.Helper()
	file := inboundMsg(key+"-file", "同名.txt", text, 0)
	caption := dispatchMsg(key+"-caption", "@codex 请核对附件")
	file.Message.Title, caption.Message.Title = peer, peer
	in := f.send(file, "buffer")["inbound"].(wxbridge.Receipt)
	f.send(caption, "buffer")
	rows := f.inFlush(4)
	if len(rows) != 1 || rows[0]["action"] != "forward" || rows[0]["peer"] != peer || rows[0]["uploaded"] != 1 {
		f.t.Fatal(rows)
	}
	id := rows[0]["id"].(string)
	note := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if note["kind"] != "ack" || note["request"] != id || note["to"] != peer {
		f.t.Fatal(note)
	}
	f.send(zoneInput{Op: "ack", ID: note["id"].(string)}, "ack")
	return vmRouteFixture{id, peer, in.Name, text}
}

func (v vmRouteFixture) op(mode string) zoneInput {
	return zoneInput{Op: "vm-files", ID: v.id, Slot: 1, Mode: mode}
}

func (v vmRouteFixture) transfer(f *collectionFlow, mode string) {
	f.t.Helper()
	action := "completed"
	if mode == "put" {
		action = "vm-stored"
	}
	s := f.z.slots[1]
	cold := s == nil || s.gateway.LocalStatus().VMState == "off"
	got := f.send(v.op(mode), action)
	trace := got["requests"].([]string)
	start, copyAt := slices.Index(trace, "vm.ensure"), slices.Index(trace, "vm.files."+mode)
	if got["id"] != v.id || got["work"] != "ws01" || got["slot"] != 1 || got["bytes"] != len(v.text) ||
		got["sha256"] != digestFile([]byte(v.text)) || len(trace) < 2 || trace[0] != "status" || (start == 1) != cold || (!cold && start != -1) || copyAt <= 0 || start >= copyAt || trace[len(trace)-1] != "rm" {
		f.t.Fatal(got)
	}
}

func (v vmRouteFixture) receive(f *collectionFlow) {
	f.t.Helper()
	f.inFlush(3)
	out := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	packet, ok := out["attachment"].(*labFile)
	if !ok || out["request"] != v.id || out["to"] != v.peer || out["downloaded"] != true ||
		packet.Name != v.name || string(packet.Data) != v.text {
		f.t.Fatal(out)
	}
	f.confirm(out)
	f.reject(v.op("get"))
	f.reject(v.op("put"))
}

func TestZonesVMRouteSameStationReverse(t *testing.T) {
	f := vmRouteFlow(t, true)
	// Both messages arrive as 同名.txt. Preserve the ingress service's
	// collision-safe names and use equal lengths to exercise the digest check.
	first := enqueueVMFile(f, "a", "主控", "alpha")
	second := enqueueVMFile(f, "b", "乙方", "bravo")
	if first.id == second.id || first.name != "同名.txt" || second.name != "同名-2.txt" {
		t.Fatal(first, second)
	}
	first.transfer(f, "put")
	f.reject(second.op("get"))
	second.transfer(f, "put")
	a, b := f.z.turns[first.id], f.z.turns[second.id]
	if a.guest == nil || b.guest == nil || a.guest.owner != b.guest.owner || a.guest.path == b.guest.path {
		t.Fatal("shared slot did not isolate guest file addresses")
	}
	f.reject(first.op("stop"))
	f.reject(second.op("stop"))
	f.reject(first.op("put"))
	a.guest.path, b.guest.path = b.guest.path, a.guest.path
	f.reject(first.op("get"))
	f.reject(second.op("get"))
	f.reject(zoneInput{Op: "dispatch-peek"})
	if a.output != nil || b.output != nil || !f.z.queue.Ready(first.id) || !f.z.queue.Ready(second.id) {
		t.Fatal("a mismatched result was published or consumed a turn")
	}
	a.guest.path, b.guest.path = b.guest.path, a.guest.path
	second.transfer(f, "get")
	second.receive(f)
	stop := f.send(first.op("stop"), "vm-stopped")
	if stop["state"] != "off" || stop["slot"] != 1 {
		t.Fatal(stop)
	}
	first.transfer(f, "get")
	first.receive(f)
	f.status("ws01", "ws02", 0, true)
}

func TestZonesVMRoutePolicyAndSentTurn(t *testing.T) {
	f := vmRouteFlow(t, true)
	v := enqueueVMFile(f, "sent", "主控", "one file")
	sent := f.send(assistCommand(v.id, ""), "assistant")
	if sent["next"] != "wait" || sent["can_compute"] != true {
		t.Fatal(sent)
	}
	v.transfer(f, "put")
	deposit := f.z.turns[v.id].guest
	f.reject(assistCommand(v.id, "提前回复"))
	f.reject(zoneInput{Op: "compute", ID: v.id, Task: "自检"})
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
	slot := f.z.slots[1]
	if _, err := slot.vmFiles(t.Context(), "ensure", "", nil); err == nil {
		t.Fatal("revocation did not reach the gateway")
	}
	for _, bad := range [][]string{{"script"}, {"native"}, {"task", "task"}, {"task", "native", "script"}} {
		if slot.gateway.SetLocalVMFileTiers(bad) == nil {
			t.Fatal("invalid local tier list", bad)
		}
	}
	f.reject(v.op("get"))
	f.reject(v.op("stop"))
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task","native"]}`, 200)
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(v.op("get"))
	f.send(zoneInput{Op: "file-link"}, "file-link")
	if f.z.turns[v.id].guest != deposit {
		t.Fatal("temporary revocation lost or replaced the deposit")
	}
	v.transfer(f, "get")
	f.reject(v.op("get"))
	f.reject(zoneInput{Op: "dispatch-peek"})
	out := f.send(zoneInput{Op: "assistant", ID: v.id, Assistant: &assistantInput{UseResult: true}}, "assistant")
	if out["next"] != "completed" || out["handle"] != sent["handle"] || !slices.Equal(out["steps"].([]string), []string{"wait", "after"}) {
		t.Fatal(out)
	}
	v.receive(f)
}

func TestZonesVMRouteRetiredStation(t *testing.T) {
	f := vmRouteFlow(t, true)
	mode, all, err := f.z.manager.StationInventory("ws01")
	if err != nil || len(all) != 2 {
		t.Fatal(err)
	}
	v := enqueueVMFile(f, "old", "主控", "older")
	v.transfer(f, "put")
	previous := f.z.slots[1]
	f.panel("POST", "/ws01/compute/disconnect", `{"slot":1}`, 200)
	f.reject(v.op("get"))
	f.send(zoneInput{Op: "stations", ID: "ws01", Mode: mode, Stations: &all}, "stations")
	f.send(zoneInput{Op: "select", Slot: 1}, "selected")
	f.reject(v.op("get"))
	lost := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if lost["request"] != v.id || lost["to"] != v.peer || lost["attachment"] != nil ||
		!strings.Contains(strings.Join(lost["parts"].([]string), ""), "原算力站已移除") {
		t.Fatal(lost)
	}
	f.confirm(lost)
	other := enqueueVMFile(f, "new", "乙方", "newer")
	other.transfer(f, "put")
	if f.z.slots[1] == previous {
		t.Fatal("retired station was reused")
	}
	f.reject(v.op("get"))
	other.transfer(f, "get")
	other.receive(f)
}

func TestZonesVMRouteStrictInput(t *testing.T) {
	plain := vmRouteFlow(t, false)
	disabled := enqueueVMFile(plain, "disabled", "主控", "test")
	for _, mode := range []string{"put", "stop", "get"} {
		plain.reject(disabled.op(mode))
	}
	if len(plain.z.slots) != 0 || !plain.z.queue.Ready(disabled.id) {
		t.Fatal("disabled action had side effects")
	}
	f := vmRouteFlow(t, true)
	v := enqueueVMFile(f, "one", "主控", "test")
	f.reject(v.op("get"))
	f.reject(v.op("stop"))
	for _, modify := range []func(*zoneInput){
		func(q *zoneInput) { q.ID = "missing" },
		func(q *zoneInput) { q.Mode = "ensure" },
		func(q *zoneInput) { q.Slot = 9 },
		func(q *zoneInput) { q.Task = "自检" },
		func(q *zoneInput) { q.Params = []string{"其他文件.txt"} },
		func(q *zoneInput) { q.Answer = "改写结果" },
		func(q *zoneInput) { q.Seconds = 1 },
	} {
		q := v.op("put")
		modify(&q)
		f.reject(q)
	}
	if len(f.z.slots) != 0 || !f.z.queue.Ready(v.id) {
		t.Fatal("invalid requests allocated a guest")
	}
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	v.transfer(f, "put")
	f.reject(v.op("put"))
	bad := v.op("get")
	bad.Slot = 2
	f.reject(bad)
	bad = v.op("get")
	bad.Params = []string{"其他文件.txt"}
	f.reject(bad)
	f.reject(zoneInput{Op: "act", ID: v.id, Answer: "提前完成"})
	v.transfer(f, "get")
	v.receive(f)
}
