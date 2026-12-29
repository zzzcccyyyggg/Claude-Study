package gate

import (
	"context"
	"net"
	"testing"
	"time"
	"wscompute/proto"
)

func TestWorkspaceAndStation(t *testing.T) {
	for account, want := range map[string]string{"ws001c": "ws001", "ws09c": "ws09", "ws1c": "", "ws1234c": "", "ws01": "", "user": ""} {
		got, err := WorkspaceOf(account)
		if got != want || (err == nil) != (want != "") {
			t.Fatal(account, got, err)
		}
	}
	for label, want := range map[string]int{"compute-station": 1, "compute-station-1": 0, "compute-station-2": 2, "compute-station-3": 3, "compute-station-4": 0, "": 0} {
		if stationSlot(label) != want {
			t.Fatal(label)
		}
	}
}
func TestSingleLiveStream(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	native := []string{"native"}
	r := &Replay{State: Snapshot{Station: &proto.StationStatus{Tiers: native}, Policy: PolicyFile{Set: native, Server: native}, Paired: true, Caps: []string{"stream", "workspace-region"}}}
	c := &control{replay: r}
	r.control = c
	for _, req := range []proto.Msg{{T: "stream.pc"}, {T: "stream.pc", ID: 4, Body: []byte("null")}, {T: "stream.pc", ID: 5, Body: []byte("{\"extra\":true}")}} {
		msg, err := c.openWorkspaceStream(req)
		var body proto.ErrorBody
		if err != nil || msg.T != "error" || msg.Decode(&body) != nil || body.Code != "badrequest" || body.Msg != "流连接请求无效" {
			t.Fatal(msg, err)
		}
	}
	if r.status().StreamConnected {
		t.Fatal("early ready")
	}
	attach := func(kind string) (net.Conn, <-chan struct{}) {
		a, b := net.Pipe()
		done := make(chan struct{})
		go func() { defer close(done); c.servePc(ctx, a) }()
		b.SetDeadline(time.Now().Add(2 * time.Second))
		req, _ := proto.NewMsg("stream.pc", 22, struct{}{})
		if err := proto.WriteMsg(b, req); err != nil {
			t.Fatal(err)
		}
		got, err := proto.ReadMsg(b)
		if err != nil || got.ID != 22 || got.T != kind {
			t.Fatal(got, err)
		}
		return b, done
	}
	stream, ended := attach("reply")
	defer stream.Close()
	duplicate, rejected := attach("error")
	duplicate.Close()
	<-rejected
	if !r.status().StreamConnected {
		t.Fatal("not ready")
	}
	cancel()
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("stream stuck")
	}
	if r.status().StreamConnected {
		t.Fatal("stale")
	}
}
