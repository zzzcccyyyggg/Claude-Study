package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
)

func TestPCPortGrammar(t *testing.T) {
	for _, tc := range []struct {
		args []string
		op   string
		n    int
	}{
		{nil, "list", 0}, {[]string{"--列出"}, "list", 0}, {[]string{"1"}, "open", 1}, {[]string{"65535", "--关"}, "close", 65535},
	} {
		q, err := pcPortRequest(tc.args)
		if err != nil || q.Op != tc.op || q.Port != tc.n {
			t.Fatal(tc, q, err)
		}
	}
	for _, args := range [][]string{{""}, {"-1"}, {"0"}, {"+1"}, {"65536"}, {"５"}, {"１２3"}, {"33\n"}, {"001"}, {"1:1"}, {"--列出", "--关"}, {"1", "--close"}, {"1", "--关", "--关"}} {
		if _, err := parsePCCommand(append([]string{"pc", "port"}, args...), nil); err == nil {
			t.Fatal(args)
		}
	}
}

func TestPCPortReply(t *testing.T) {
	q := proto.VMPortRequest{Op: "list"}
	for _, v := range [][]int{nil, {0}, {65536}, {-7}, {2, 1}, {1, 1}, {1, 2, 3, 4, 5, 6, 7, 8, 9}} {
		if text, e := portResultText(q, v); e == nil || text != "" || e.Error() != "算力站回复的端口清单无效" {
			t.Fatal(v, text, e)
		}
	}
	for _, a := range []struct {
		op    string
		ports []int
	}{{"close", []int{42}}, {"open", []int{4}}} {
		if _, e := portResultText(proto.VMPortRequest{Op: a.op, Port: 42}, a.ports); e == nil || !strings.Contains(e.Error(), "未确认") {
			t.Fatal(a)
		}
	}
}

func TestPCPortPermission(t *testing.T) {
	for _, enable := range []bool{false, true} {
		f := vmRouteFlow(t, enable)
		turn := assistantVMSent(f, "ask", "主控", "说明", 0)
		f.reject(zoneInput{Op: "pc-port", ID: turn["id"].(string), Params: []string{"42"}})
		q := pcObservation(turn, "port", "42")
		bad := pcObservation(turn, "port", "42")
		bad.PC.Handle += "lost"
		f.reject(bad)
		if !enable {
			f.reject(q)
			continue
		}
		f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
		f.reject(q)
		if len(f.z.slots) != 0 {
			t.Fatal("denied command started a guest")
		}
		f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task","native"]}`, 200)
		f.send(q, "pc-port")
		s := f.z.slots[1]
		if !s.gateway.LocalStatus().StreamConnected {
			t.Fatal("missing stream")
		}
		f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
		f.reject(q)
		if s.gateway.LocalStatus().StreamConnected || s.portTurn != "" || len(s.portTimes) != 0 {
			t.Fatal("stream survived revocation")
		}
		f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task","native"]}`, 200)
		if v := assistantVMCommand(f, turn, 1, "pc-port", "port"); len(v["ports"].([]int)) != 0 {
			t.Fatal(v)
		}
	}
}

func TestPCPortLimitAndLifetime(t *testing.T) {
	f := vmRouteFlow(t, true)
	turn := assistantVMSent(f, "turn", "主控", "说明", 0)
	call := func(args ...string) row {
		return f.send(pcObservation(turn, append([]string{"port"}, args...)...), "pc-port")
	}
	if v := call("1", "--关"); v["state"] != "off" || v["stream_connected"] != false || !slices.Equal(v["requests"].([]string), []string{"status", "port"}) {
		t.Fatal(v)
	}
	got := call("65535")
	if got["stream_connected"] != true || !slices.Equal(got["ports"].([]int), []int{65535}) || !slices.Equal(got["requests"].([]string), []string{"status", "vm.ensure", "status", "status", "stream", "status", "port"}) {
		t.Fatal(got)
	}
	origin := f.z.now
	f.z.now = origin.Add(time.Second)
	for i := 7; i >= 1; i-- {
		if v := call(fmt.Sprint(i)); v["exit_code"] != 0 {
			t.Fatal(v)
		}
	}
	if v := call("8"); v["exit_code"] != 1 || v["stderr"] != "最多登记 8 个端口" || v["ports"] != nil {
		t.Fatal(v)
	}
	if v := call("65535"); !slices.Equal(v["ports"].([]int), []int{1, 2, 3, 4, 5, 6, 7, 65535}) {
		t.Fatal(v)
	}
	// Reopening an existing registration does not renew its original expiry.
	f.z.now = origin.Add(24 * time.Hour)
	f.z.expireStations()
	if v := call("--列出"); !slices.Equal(v["ports"].([]int), []int{1, 2, 3, 4, 5, 6, 7}) {
		t.Fatal(v)
	}
	f.z.now = f.z.now.Add(time.Second)
	f.z.expireStations()
	if v := call(); len(v["ports"].([]int)) != 0 {
		t.Fatal(v)
	}
	f.reject(pcObservation(turn, "vm", "stop"))
}

func TestPCPortSingleConflict(t *testing.T) {
	f := vmRouteFlow(t, true)
	f.send(zoneInput{Op: "station-mode", Mode: "single"}, "station-mode")
	turn := assistantVMSent(f, "claim", "主控", "说明", 0)
	assistantVMCommand(f, turn, 1, "pc-port", "port", "3259")
	f.send(zoneInput{Op: "select", Slot: 2}, "selected")
	f.reject(pcObservation(turn, "--站", "1", "port", "3259", "--关"))
	got := f.send(pcObservation(turn, "port", "3259"), "pc-port")
	if got["owner"] != 1 || got["slot"] != 2 || got["exit_code"] != 1 || !strings.Contains(got["stderr"].(string), "pc 用 1 后 pc port 3259 --关") ||
		len(got["requests"].([]string)) != 0 || f.z.slots[2] != nil {
		t.Fatal(got)
	}
}

func TestPCPortPowerAndStream(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		blocked                          bool
		boot, connected, attempts, polls int
	}{
		{"busy", false, 3, 1, 1, 0}, {"revoked", true, 0, 0, 0, 0}, {"timeout", false, 1, 1, 0, 140},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var boot, connected, ops, polls int
			c := pcPortClient{slot: 1, wait: func(context.Context) error { return nil }, connect: func(context.Context) error { connected++; return nil }}
			c.ask = func(slot int, kind string, body, reply any) error {
				switch kind {
				case "status":
					state := "off"
					if boot >= tc.boot {
						state = "running"
					}
					granted := !tc.blocked
					if connected > 0 && tc.name == "timeout" {
						polls++
					}
					*reply.(*proto.PcStatus) = proto.PcStatus{Online: true, Effective: []string{"native"}, VMPortSupported: true, VMWebSharing: &granted, VMState: state, StreamSupported: true, StreamConnected: connected > 0 && tc.name != "timeout"}
				case "vm.ensure":
					boot++
					if boot < tc.boot {
						return &pcPortFailure{code: 1, remote: "busy", text: "每秒请求过多，请稍后再试"}
					}
				case "port":
					ops++
					return &pcPortFailure{code: 1, remote: "busy", text: "每秒请求过多，请稍后再试"}
				default:
					t.Fatal(kind)
				}
				return nil
			}
			v, e := c.run(t.Context(), proto.VMPortRequest{Op: "open", Port: 81})
			if e != nil || v["exit_code"] != 1 || boot != tc.boot || connected != tc.connected || ops != tc.attempts || polls != tc.polls {
				t.Fatal(v, e, boot, connected, ops, polls)
			}
		})
	}
}

func TestPCPortPausedAndOffline(t *testing.T) {
	f := vmRouteFlow(t, true)
	turn := assistantVMSent(f, "turn", "主控", "说明", 0)
	mode, all, err := f.z.manager.StationInventory("ws01")
	if err != nil || len(all) != 2 {
		t.Fatal(err, all)
	}
	set := func(online, paused bool) {
		all[0].Online, all[0].Paused = online, paused
		f.send(zoneInput{Op: "stations", ID: "ws01", Mode: mode, Stations: &all}, "stations")
	}
	cmd := pcObservation(turn, "port", "2314")
	f.send(cmd, "pc-port")
	s := f.z.slots[1]
	set(true, true)
	if s.gateway.LocalStatus().StreamConnected {
		t.Fatal("pause retained active stream")
	}
	if v := f.send(cmd, "pc-port"); v["exit_code"] != 1 || v["stderr"] != "本地算力站已暂停" {
		t.Fatal(v)
	}
	set(false, false)
	if v := f.send(cmd, "pc-port"); v["exit_code"] != 3 || !strings.HasPrefix(v["stderr"].(string), "1 号算力站") || !slices.Equal(v["requests"].([]string), []string{"status"}) {
		t.Fatal(v)
	}
	set(true, false)
	if v := assistantVMCommand(f, turn, 1, "pc-port", "port"); len(v["ports"].([]int)) != 0 {
		t.Fatal(v)
	}
	f.send(cmd, "pc-port")
	f.send(zoneInput{Op: "zone-stop", Zone: "work"}, "zone-stopped")
	if s.gateway.LocalStatus().StreamConnected {
		t.Fatal("workspace stop did not close stream")
	}
	f.reject(cmd)
}

func TestPCPortTextOnly(t *testing.T) {
	f := vmRouteFlow(t, true)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	f.send(assistMessage("port-turn", "@codex 请查看本台客机登记"), "forward")
	turn := tickSent(f)
	f.reject(pcObservation(turn, "vm", "stop"))
	assistantVMCommand(f, turn, 1, "pc-port", "port", "8111")
	f.reject(pcObservation(turn, "ls", "素材"))
	assistantVMCommand(f, turn, 1, "pc-vm-stop", "vm", "stop")
	f.reject(pcObservation(turn, "vm", "stop"))
}
