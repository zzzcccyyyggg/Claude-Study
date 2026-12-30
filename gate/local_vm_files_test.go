package gate

import (
	"net"
	"slices"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/vmproto"
)

func TestLocalToolReceiptsDoNotChangeOtherChannels(t *testing.T) {
	tiers := []string{"task", "native"}
	base := []string{"workspace-region", "stream", "vm-files", "vm-toolchain"}
	for _, tc := range []string{"ordinary", "control", "exec", "no-files", "no-stream", "no-toolchain", "unpaired", "late", "native-only", "task-only"} {
		t.Run(tc, func(t *testing.T) {
			r := &Replay{State: Snapshot{Paired: true, Caps: base, Policy: PolicyFile{Server: tiers, Set: tiers}}}
			if tc != "ordinary" && tc != "late" {
				r.EnableLocalToolReceipts()
			}
			caps := slices.Clone(base)
			switch tc {
			case "control":
				r.control = &control{replay: r}
			case "exec":
				caps = append(caps, "vm-exec")
			case "no-files":
				caps = slices.Delete(caps, 2, 3)
			case "no-stream":
				caps = slices.Delete(caps, 1, 2)
			case "no-toolchain":
				caps = caps[:3]
			case "unpaired":
				r.State.Paired = false
			case "native-only":
				r.State.Policy.Set = tiers[1:]
			case "task-only":
				r.State.Policy.Set = tiers[:1]
			}
			a, b := net.Pipe()
			defer b.Close()
			_ = a.SetDeadline(time.Now().Add(time.Second))
			session := proto.NewSession(a, proto.Negotiated{Version: 1, Caps: caps}, 0, 0)
			r.peer = &Gate{sess: session, status: &proto.StationStatus{Tiers: tiers, VMState: "running"}}
			defer r.Close()
			if tc == "late" {
				r.EnableLocalToolReceipts()
			}
			st := r.LocalStatus()
			normalExec := tc == "exec"
			if st.StreamConnected || st.VMExecSupported != normalExec || st.VMToolchainSupported != (normalExec || tc == "native-only" || tc == "task-only") {
				t.Fatal("unexpected toolchain capability", st)
			}
			denied := func(kind string, q any, code string) {
				t.Helper()
				m, e := proto.NewMsg(kind, 12, q)
				if e != nil {
					t.Fatal(e)
				}
				reply, e := r.Handle(m)
				var body proto.ErrorBody
				if e != nil || reply.T != "error" || reply.Decode(&body) != nil || body.Code != code || r.peer.nextID != 0 {
					t.Fatal(kind, body, e, r.peer.nextID)
				}
			}
			want := "disabled"
			if normalExec {
				// A full native station still needs its actual stream.
				want = "offline"
			} else {
				denied("exec.read", vmproto.ExecRead{ID: "vm-abcdefghijklmnopqrstuvwxyz"}, "denied")
			}
			denied("toolchain", vmproto.ToolchainRequest{Op: "apt", Packages: []string{"jq"}}, want)
		})
	}
}

func TestPublishLocalVMFileRegion(t *testing.T) {
	both := []string{"task", "native", "script"}
	caps := []string{"workspace-region", "vm-files"}
	region := proto.WorkspaceRegion{Timezone: "Asia/Shanghai", Locale: "zh_CN.UTF-8"}
	var empty Replay
	if empty.PublishLocalVMFileRegion(region) == nil {
		t.Fatal("no local channel")
	}
	for _, test := range []string{"ok", "unpaired", "bad-region", "local-timezone", "no-region", "no-files", "station-no-files", "server-task", "set-task", "guest-task", "guest-native", "paused"} {
		t.Run(test, func(t *testing.T) {
			r := &Replay{State: Snapshot{Paired: true, Caps: caps, Policy: PolicyFile{Server: both, Set: both}}}
			st := proto.StationStatus{Tiers: both, VMState: "off"}
			peerCaps := caps
			next := region
			switch test {
			case "unpaired":
				r.State.Paired = false
			case "bad-region":
				next.Locale = ""
			case "local-timezone":
				next.Timezone = "Local"
			case "no-region":
				r.State.Caps = caps[1:]
			case "no-files":
				r.State.Caps = caps[:1]
			case "station-no-files":
				peerCaps = caps[:1]
			case "server-task":
				r.State.Policy.Server = both[:1]
			case "set-task":
				r.State.Policy.Set = both[:1]
			case "guest-task":
				st.Tiers = both[:1]
			case "guest-native":
				st.Tiers = both[1:2]
			case "paused":
				st.Paused = true
			}
			a, b := net.Pipe()
			defer b.Close()
			defer a.Close()
			_ = b.SetDeadline(time.Now().Add(5 * time.Second))
			done := make(chan error, 1)
			go func() { done <- r.AttachLocal(a) }()
			if _, err := proto.Handshake(b, proto.Hello{Role: "station", Min: 1, Max: 1, Caps: peerCaps}, 3*time.Second); err != nil {
				t.Fatal(err)
			}
			mustSend(t, b, "station.status", 0, st)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			// A separate marker makes a denied grant observable without a sleep.
			go func() {
				done <- r.PublishLocalVMFileRegion(next)
				m, _ := proto.NewMsg("test.done", 0, struct{}{})
				_ = r.peer.sess.Send(m)
			}()
			m := mustRead(t, b)
			if test == "ok" {
				var p proto.Policy
				if m.T != "policy" || m.ID != 0 || m.Decode(&p) != nil || p.Region == nil || *p.Region != region || !slices.Equal(p.Allowed, []string{"task", "native"}) {
					t.Fatal(m, p)
				}
				m = mustRead(t, b)
			}
			if err := <-done; m.T != "test.done" || (err == nil) != (test == "ok") {
				t.Fatal(m, err)
			}
		})
	}
}
