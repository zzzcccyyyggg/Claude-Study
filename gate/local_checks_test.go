package gate

import (
	"net"
	"slices"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

func TestLocalCheckOptIn(t *testing.T) {
	tiers := []string{"task", "native"}
	caps := []string{"stream", "workspace-region", "vm-files", "vm-project-sync"}
	for _, name := range []string{"ordinary", "metadata-only", "opted-in", "late", "control", "unpaired", "no-files", "no-sync", "vm-exec", "paused", "off", "task-only", "native-only"} {
		t.Run(name, func(t *testing.T) {
			r := &Replay{State: Snapshot{Paired: true, Caps: caps, Policy: PolicyFile{Server: tiers, Set: tiers}}}
			if name != "late" && name != "ordinary" && name != "metadata-only" {
				r.EnableLocalChecks()
				r.EnableLocalChecks()
				if !slices.Equal(r.State.Caps, append(slices.Clone(caps), station.LocalChecksCap)) {
					t.Fatal(r.State.Caps)
				}
			}
			peerCaps := append(slices.Clone(caps), station.LocalChecksCap)
			status := &proto.StationStatus{Tiers: tiers, VMState: "running"}
			switch name {
			case "ordinary":
				peerCaps = caps
			case "opted-in":
				peerCaps = caps // local request alone is insufficient
			case "control":
				r.control = &control{replay: r}
			case "unpaired":
				r.State.Paired = false
			case "no-files":
				peerCaps = slices.Delete(peerCaps, 2, 3)
			case "no-sync":
				peerCaps = slices.Delete(peerCaps, 3, 4)
			case "vm-exec":
				peerCaps = append(peerCaps, "vm-exec")
			case "paused":
				status.Paused = true
			case "off":
				status.VMState = "off"
			case "task-only":
				r.State.Policy.Set = tiers[:1]
			case "native-only":
				r.State.Policy.Set = tiers[1:]
			}
			a, b := net.Pipe()
			defer b.Close()
			_ = a.SetDeadline(time.Now().Add(2 * time.Second))
			session := proto.NewSession(a, proto.Negotiated{Version: 1, Caps: peerCaps}, 0, 0)
			r.peer = &Gate{sess: session, status: status}
			defer r.Close()
			if name == "late" {
				r.EnableLocalChecks()
			}
			const id = "vm-abcdefghijklmnopqrstuvwxyz"
			for _, q := range []struct {
				op   string
				body any
			}{
				{"exec", station.NativeCommand{Argv: []string{"pwd"}}},
				{"wait", station.TaskAction{ID: id}},
				{"cancel", station.TaskAction{ID: id}},
				{"exec.read", vmproto.ExecRead{ID: id}},
			} {
				req, err := proto.NewMsg(q.op, 3, q.body)
				if err != nil {
					t.Fatal(err)
				}
				reply, err := r.Handle(req)
				if err != nil || reply.T != "error" || reply.ID != 3 || r.peer.nextID != 0 {
					t.Fatal(q.op, reply, err)
				}
			}
		})
	}
}

func TestLocalCheckNormalGuestUnaffected(t *testing.T) {
	tiers := []string{"task", "native"}
	caps := []string{"stream", "workspace-region", "vm-project-sync", "vm-files", "vm-exec"}
	r := &Replay{State: Snapshot{Paired: true, Caps: caps, Policy: PolicyFile{Server: tiers, Set: tiers}}}
	r.EnableLocalChecks()
	if r.localChecks || slices.Contains(r.State.Caps, station.LocalChecksCap) {
		t.Fatal("changed regular station capabilities")
	}
	a, b := net.Pipe()
	defer b.Close()
	_ = a.SetDeadline(time.Now().Add(2 * time.Second))
	session := proto.NewSession(a, proto.Negotiated{Version: 1, Caps: caps}, 0, 0)
	r.peer = &Gate{sess: session, status: &proto.StationStatus{Tiers: tiers, VMState: "running"}}
	defer r.Close()
	msg, err := proto.NewMsg("exec", 2, station.NativeCommand{Argv: []string{"pwd"}})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := r.Handle(msg)
	var fault proto.ErrorBody
	if err != nil || reply.T != "error" || reply.Decode(&fault) != nil || fault.Code != "offline" || r.peer.nextID != 0 {
		t.Fatal("regular station must still require its negotiated stream", fault, err)
	}
}

func TestLocalCheckWireValidation(t *testing.T) {
	caps := []string{"stream", "workspace-region", "vm-files", "vm-project-sync"}
	tiers := []string{"task", "native"}
	r := &Replay{State: Snapshot{Paired: true, Caps: caps, Policy: PolicyFile{Server: tiers, Set: tiers}}}
	r.EnableLocalChecks()
	a, b := net.Pipe()
	defer b.Close()
	_ = a.SetDeadline(time.Now().Add(2 * time.Second))
	sess := proto.NewSession(a, proto.Negotiated{Version: 1, Caps: r.State.Caps}, 0, 0)
	r.peer = &Gate{sess: sess, status: &proto.StationStatus{Tiers: tiers, VMState: "running"}}
	defer r.Close()
	if st := r.LocalStatus(); !r.localCheckChannel(st) || st.VMExecSupported || st.StreamConnected {
		t.Fatal(st)
	}
	for _, tc := range []struct{ op, raw string }{
		{"exec", `{"argv":["true"],"Env":[]}`},
		{"exec", `{"argv":["pwd"],"env":null}`},
		{"exec", `{"argv":["false"],"argv":["true"]}`},
		{"exec", `{"ARGV":["pwd"]}`},
		{"exec", `{"argv":["echo",null]}`},
		{"exec", `{"argv":["pwd"],"extra":true}`},
		{"exec", `{"argv":["wc","-c","file"]}`},
		{"exec", `{"project":"one","argv":["sha256sum","dir/file"]}`},
		{"cancel", `{"id":"vm-abcdefghijklmnopqrstuvwxyz","signal":"term"}`},
		{"wait", `{"id":"vm-abc"}`},
		{"exec.read", `{"id":"vm-abcdefghijklmnopqrstuvwxyz","offset":-1}`},
		{"exec.read", `{"id":"vm-abcdefghijklmnopqrstuvwxyz","waitMs":30001}`},
		{"exec.read", `{"id":"vm-abcdefghijklmnopqrstuvwxyz","ID":"other"}`},
		{"exec.read", `{"id":"abcdefghijklmnopqrstuvwxyz"}`},
	} {
		reply, err := r.Handle(proto.Msg{T: tc.op, ID: 3, Body: []byte(tc.raw)})
		var failure proto.ErrorBody
		if err != nil || reply.T != "error" || reply.Decode(&failure) != nil || failure.Code != "bad_request" || r.peer.nextID != 0 {
			t.Fatal(tc.op, failure, err)
		}
	}
}
