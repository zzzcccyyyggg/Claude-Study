package gate

import (
	"context"
	"errors"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"wscompute/proto"
)

func localPortReplay(t *testing.T, caps []string) (*Replay, net.Conn) {
	t.Helper()
	tiers := []string{"task", "native"}
	r := &Replay{State: Snapshot{Paired: true, Caps: caps, Policy: PolicyFile{Set: tiers, Server: tiers}}}
	r.EnableLocalToolReceipts()
	a, b := net.Pipe()
	t.Cleanup(func() { b.Close(); r.Close() })
	b.SetDeadline(time.Now().Add(5 * time.Second))
	done := make(chan error, 1)
	go func() { done <- r.AttachLocal(a) }()
	if _, err := proto.Handshake(b, proto.Hello{Role: "station", Min: 1, Max: 1, Caps: caps}, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	mustSend(t, b, "station.status", 0, proto.StationStatus{VMState: "running", Tiers: tiers})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return r, b
}

func localPortCaps() []string {
	return []string{"workspace-region", "stream", "vm-files", "vm-port", "vm-toolchain"}
}

func localPortRequest(t *testing.T, r *Replay, op string, number int, fail string, want ...int) {
	t.Helper()
	m, err := proto.NewMsg("port", 41, proto.VMPortRequest{Op: op, Port: number})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := r.Handle(m)
	if err != nil || reply.ID != m.ID {
		t.Fatal(reply, err)
	}
	if fail != "" {
		var fault proto.ErrorBody
		if reply.T != "error" || reply.Decode(&fault) != nil || fault.Code != fail {
			t.Fatalf("%s %d: expected %s, got %s", op, number, fail, reply.Body)
		}
		return
	}
	var result proto.VMPortReply
	if reply.T != "reply" || reply.Decode(&result) != nil || result.Ports == nil || !slices.Equal(result.Ports, want) {
		t.Fatalf("%s %d: expected %v, got %s", op, number, want, reply.Body)
	}
}

func TestLocalPortStreamFrames(t *testing.T) {
	r, _ := localPortReplay(t, localPortCaps())
	check := func(active bool) {
		st := r.LocalStatus()
		if st.StreamConnected != active || !st.VMPortSupported || !st.VMToolchainSupported || st.VMExecSupported || !r.localToolChannel(st) {
			t.Fatal("changed the local tool channel or advertised the wrong stream", st)
		}
	}
	check(false)
	localPortRequest(t, r, "list", 0, "")
	localPortRequest(t, r, "close", 1, "")
	localPortRequest(t, r, "open", 1, "offline")
	ctx, cancel := context.WithCancel(t.Context())
	err := r.OpenLocalPortStream(ctx)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	check(true)
	localPortRequest(t, r, "open", 0, "badrequest")
	localPortRequest(t, r, "open", 65536, "badrequest")
	localPortRequest(t, r, "open", 65535, "", 65535)
	if err = r.OpenLocalPortStream(t.Context()); err != nil {
		t.Fatal(err)
	}
	var ports = []int{65535}
	for n := 1; n < proto.MaxVMPorts; n++ {
		ports = slices.Insert(ports, n-1, n)
		localPortRequest(t, r, "open", n, "", ports...)
	}
	localPortRequest(t, r, "open", 1, "", ports...)
	localPortRequest(t, r, "open", 8, "port_limit")
	localPortRequest(t, r, "list", 0, "", ports...)
	localPortRequest(t, r, "close", 1, "", ports[1:]...)
	localPortRequest(t, r, "close", 1, "", ports[1:]...)
	r.CloseLocalPortStream()
	r.CloseLocalPortStream()
	check(false)
	if err = r.OpenLocalPortStream(t.Context()); err != nil {
		t.Fatal(err)
	}
	localPortRequest(t, r, "list", 0, "")
	r.Close()
	if r.LocalStatus().Online || r.OpenLocalPortStream(t.Context()) == nil {
		t.Fatal("closed station revived")
	}
}

func TestLocalPortStreamAdmission(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	empty := new(Replay)
	empty.CloseLocalPortStream()
	if empty.OpenLocalPortStream(t.Context()) == nil {
		t.Fatal("missing station")
	}
	for i := range 4 {
		caps := slices.Delete(localPortCaps(), i, i+1)
		r, _ := localPortReplay(t, caps)
		if r.OpenLocalPortStream(t.Context()) == nil || r.LocalStatus().StreamConnected {
			t.Fatal("missing required capability", caps)
		}
	}
	full, _ := localPortReplay(t, append(localPortCaps(), "vm-exec"))
	if full.OpenLocalPortStream(t.Context()) == nil {
		t.Fatal("full native station admitted to the local adapter")
	}
	r, _ := localPortReplay(t, localPortCaps())
	if !errors.Is(r.OpenLocalPortStream(ctx), context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	r.State.Paired = false
	if r.OpenLocalPortStream(t.Context()) == nil {
		t.Fatal("unpaired station")
	}
	r.State.Paired = true
	r.State.Policy.Set = []string{"task"}
	if r.OpenLocalPortStream(t.Context()) == nil {
		t.Fatal("native tier disabled")
	}
	r.State.Policy.Set = []string{"task", "native"}
	c := &control{replay: r, attached: true}
	r.control = c
	if r.OpenLocalPortStream(t.Context()) == nil {
		t.Fatal("external control overridden")
	}
	r.CloseLocalPortStream()
	if !c.active() {
		t.Fatal("external stream closed")
	}
}

func TestLocalPortStreamStatus(t *testing.T) {
	r, b := localPortReplay(t, localPortCaps())
	tiers := []string{"task", "native"}
	off := false
	update := func(status proto.StationStatus) {
		mustSend(t, b, "station.status", 0, status)
		// The loop receives this barrier only after processing station.status.
		mustSend(t, b, "reply", 0, struct{}{})
	}
	for _, bad := range []proto.StationStatus{
		{Tiers: tiers, VMState: "running", Paused: true},
		{Tiers: tiers, VMState: "running", VMWebSharing: &off},
		{Tiers: tiers[:1], VMState: "running"},
		{Tiers: tiers, VMState: "off"},
	} {
		if err := r.OpenLocalPortStream(t.Context()); err != nil {
			t.Fatal(err)
		}
		localPortRequest(t, r, "open", 8123, "", 8123)
		update(bad)
		if r.LocalStatus().StreamConnected || r.OpenLocalPortStream(t.Context()) == nil {
			t.Fatal("revocation ignored", bad)
		}
		update(proto.StationStatus{Tiers: tiers, VMState: "running"})
		localPortRequest(t, r, "list", 0, "")
	}
}

func TestLocalPortStreamStopAndPolicy(t *testing.T) {
	r, b := localPortReplay(t, localPortCaps())
	for _, op := range []string{"vm.stop", "policy"} {
		if err := r.OpenLocalPortStream(t.Context()); err != nil {
			t.Fatal(err)
		}
		localPortRequest(t, r, "open", 123, "", 123)
		done := make(chan error, 1)
		go func() {
			if op == "policy" {
				done <- r.SetLocalVMFileTiers([]string{"task"})
				return
			}
			m, _ := proto.NewMsg(op, 3, struct{}{})
			reply, err := r.Handle(m)
			if err == nil && reply.T != "reply" {
				err = errors.New("stop was not forwarded")
			}
			done <- err
		}()
		request := mustRead(t, b)
		if request.T != op {
			t.Fatal(request.T)
		}
		if op == "vm.stop" {
			mustSend(t, b, "reply", request.ID, struct{}{})
		}
		if err := <-done; err != nil || r.LocalStatus().StreamConnected {
			t.Fatal(op, err)
		}
	}
	localPortRequest(t, r, "list", 0, "disabled")
}

func TestLocalPortStreamCloseInFlight(t *testing.T) {
	r, _ := localPortReplay(t, localPortCaps())
	var workers sync.WaitGroup
	for range 12 {
		if err := r.OpenLocalPortStream(t.Context()); err != nil {
			t.Fatal(err)
		}
		workers.Go(func() {
			m, _ := proto.NewMsg("port", 3, proto.VMPortRequest{Op: "open", Port: 123})
			_, _ = r.Handle(m)
		})
		workers.Go(r.CloseLocalPortStream)
	}
	workers.Go(r.Close)
	workers.Wait()
	if r.LocalStatus().StreamConnected {
		t.Fatal("stream outlived station")
	}
}
