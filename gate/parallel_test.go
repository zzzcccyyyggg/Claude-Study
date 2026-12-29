package gate

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
	"wscompute/proto"
)

func testControlPeer(t *testing.T) (*control, net.Conn) {
	t.Helper()
	tiers := []string{"native", "task"}
	a, b := net.Pipe()
	b.SetDeadline(time.Now().Add(5 * time.Second))
	r := &Replay{State: Snapshot{Policy: PolicyFile{Set: tiers, Server: tiers}, Paired: true}}
	c := &control{replay: r}
	r.control = c
	r.peer = &Gate{sess: proto.NewSession(a, proto.Negotiated{Caps: []string{"stream", "workspace-region"}}, time.Hour, 5*time.Second), status: &proto.StationStatus{Tiers: tiers}, since: time.Now()}
	done := make(chan struct{})
	go func() { defer close(done); r.peer.stationLoop() }()
	t.Cleanup(func() {
		b.Close()
		r.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("station loop did not stop")
		}
	})
	return c, b
}
func controlConn(t *testing.T, c *control) (net.Conn, <-chan struct{}) {
	t.Helper()
	a, b := net.Pipe()
	b.SetDeadline(time.Now().Add(5 * time.Second))
	done := make(chan struct{})
	go func() { defer close(done); c.servePc(context.Background(), a) }()
	t.Cleanup(func() {
		b.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("connection workers did not stop")
		}
	})
	return b, done
}
func mustSend(t *testing.T, conn net.Conn, kind string, id uint64, value any) {
	t.Helper()
	m, err := proto.NewMsg(kind, id, value)
	if err != nil {
		t.Fatal(err)
	}
	if err = proto.WriteMsg(conn, m); err != nil {
		t.Fatal(kind, id, err)
	}
}
func mustRead(t *testing.T, conn net.Conn) proto.Msg {
	t.Helper()
	m, e := proto.ReadMsg(conn)
	if e != nil {
		t.Fatal(e)
	}
	return m
}
func TestPCConcurrentForwarding(t *testing.T) {
	c, station := testControlPeer(t)
	pc, _ := controlConn(t, c)
	var pending []proto.Msg
	for i := 1; i <= 16; i++ {
		mustSend(t, pc, "jobs", uint64(100+i), i)
		pending = append(pending, mustRead(t, station))
	}
	// The seventeenth forward gets an immediate busy response, but status
	// and other control connections still work.
	mustSend(t, pc, "jobs", 117, 17)
	rejected := mustRead(t, pc)
	var body proto.ErrorBody
	if rejected.ID != 117 || rejected.T != "error" || rejected.Decode(&body) != nil || body.Code != "busy" || body.Msg != "同时在途的请求太多" {
		t.Fatal(rejected)
	}
	mustSend(t, pc, "status", 118, struct{}{})
	if s := mustRead(t, pc); s.T != "reply" || s.ID != 118 {
		t.Fatal(s)
	}
	if ping := mustRead(t, station); ping.T != "ping" {
		t.Fatal(ping)
	}
	mustSend(t, station, "pong", 0, nil)
	other, _ := controlConn(t, c)
	mustSend(t, other, "jobs", 101, 49)
	extra := mustRead(t, station)
	mustSend(t, station, "reply", extra.ID, 49)
	var n int
	if x := mustRead(t, other); x.ID != 101 || x.Decode(&n) != nil || n != 49 {
		t.Fatal(x)
	}
	for i := 15; i >= 0; i-- {
		mustSend(t, station, "reply", pending[i].ID, i+1)
	}
	seen := map[int]bool{}
	for range 16 {
		x := mustRead(t, pc)
		if x.T != "reply" || x.Decode(&n) != nil || x.ID != uint64(100+n) || seen[n] {
			t.Fatal(x)
		}
		seen[n] = true
	}
}

func TestPCDisconnectDropsOutstanding(t *testing.T) {
	c, station := testControlPeer(t)
	pc, done := controlConn(t, c)
	mustSend(t, pc, "jobs", 41, 1)
	old := mustRead(t, station)
	pc.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("PC cancellation stalled")
	}
	g := c.replay.peer
	g.mu.Lock()
	pending := len(g.pending)
	g.mu.Unlock()
	if pending != 0 {
		t.Fatal("stale requests", pending)
	}
	second, _ := controlConn(t, c)
	mustSend(t, second, "jobs", 41, 2)
	live := mustRead(t, station)
	if old.ID == live.ID {
		t.Fatal("reused pending ID")
	}
	mustSend(t, station, "reply", old.ID, 1)
	mustSend(t, station, "reply", live.ID, 2)
	var got int
	if v := mustRead(t, second); v.ID != 41 || v.Decode(&got) != nil || got != 2 {
		t.Fatal(v)
	}
}
func TestStationRevokesLiveStream(t *testing.T) {
	c, station := testControlPeer(t)
	for _, next := range []proto.StationStatus{{Tiers: []string{"native"}, Paused: true}, {Tiers: []string{"task"}}} {
		pc, done := controlConn(t, c)
		mustSend(t, pc, "stream.pc", 42, struct{}{})
		if v := mustRead(t, pc); v.T != "reply" {
			t.Fatal(v)
		}
		old := c.epoch()
		mustSend(t, station, "station.status", 0, next)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("revocation delayed")
		}
		if c.active() || c.epoch() != nil || c.replay.status().StreamConnected {
			t.Fatal("stream retained")
		}
		select {
		case <-old.done:
		default:
			t.Fatal("stale port reservations")
		}
		if _, err := pc.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
		rejected, _ := controlConn(t, c)
		mustSend(t, rejected, "stream.pc", 44, struct{}{})
		if v := mustRead(t, rejected); v.T != "error" {
			t.Fatal(v)
		}
		mustSend(t, station, "station.status", 0, proto.StationStatus{Tiers: []string{"native"}})
		// A ping/pong barrier observes the preceding station.status.
		mustSend(t, station, "ping", 0, nil)
		if response := mustRead(t, station); response.T != "pong" {
			t.Fatal(response)
		}
	}
}

func TestAttachmentAdmissionBudget(t *testing.T) {
	for _, name := range []string{"stream.pc", "xfer.pc"} {
		r := &Replay{}
		for i := 0; i < 64; i++ {
			r.window.take(time.Now().Add(time.Second))
		}
		client, done := controlConn(t, &control{replay: r})
		mustSend(t, client, name, 55, struct{}{})
		v := mustRead(t, client)
		var b proto.ErrorBody
		if v.T != "error" || v.ID != 55 || v.Decode(&b) != nil || b.Code != "busy" || b.Msg != "每秒请求过多，请稍后再试" {
			t.Fatal(v)
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("rate limited attachment held open")
		}
	}
}

func TestLivePolicyRevokesStream(t *testing.T) {
	c, station := testControlPeer(t)
	g := c.replay.peer
	dir := t.TempDir()
	write := func(filename, body string) {
		tmp := filepath.Join(dir, "new")
		if e := os.WriteFile(tmp, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
		if e := os.Rename(tmp, filepath.Join(dir, filename)); e != nil {
			t.Fatal(e)
		}
	}
	// Compare identity against an expendable file. No live listener is needed.
	write("sock", "a")
	info, e := os.Lstat(filepath.Join(dir, "sock"))
	if e != nil {
		t.Fatal(e)
	}
	g.controlSocket = info
	g.cfg.SockPath = filepath.Join(dir, "sock")
	g.cfg.PolicyPath = filepath.Join(dir, "policy.json")
	g.cfg.PolicyEvery = 10 * time.Millisecond
	write("policy.json", `{"server":["native","task"],"set":["native"]}`)
	valid := `{"timezone":"Asia/Shanghai","locale":"zh_CN.UTF-8"}`
	write("region.json", valid)
	life, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- g.policyLoop(life) }()
	expect := func(tier string, region bool) {
		t.Helper()
		m := mustRead(t, station)
		var p proto.Policy
		if m.T != "policy" || m.ID != 0 || m.Decode(&p) != nil || (p.Region != nil) != region {
			t.Fatal(m, p)
		}
		if tier == "" {
			if len(p.Allowed) != 0 || c.replay.status().StreamConnected {
				t.Fatal("access during policy replacement", p)
			}
		} else if len(p.Allowed) != 1 || p.Allowed[0] != tier {
			t.Fatal(m, p)
		}
	}
	expect("native", true)
	for i := 0; i < 3; i++ {
		pc, closed := controlConn(t, c)
		mustSend(t, pc, "stream.pc", 1, struct{}{})
		if v := mustRead(t, pc); v.T != "reply" {
			t.Fatal(i, v)
		}
		switch i {
		case 0:
			write("region.json", `{"timezone":"zone","locale":"zh_CN.UTF-8"}`)
			expect("native", false)
		case 1:
			// Replacing a file is not atomic on all test platforms.
			// Exercise the deny-all interval explicitly and require the
			// stream to have closed before the replacement is published.
			write("policy.json", "{}")
			expect("", true)
			write("policy.json", `{"server":["native","task"],"set":["task"]}`)
			expect("task", true)
		case 2:
			write("sock", "b")
		}
		select {
		case <-closed:
		case <-time.After(2 * time.Second):
			t.Fatal("stream retained", i)
		}
		if g.streamAllowed() || c.replay.status().StreamConnected {
			t.Fatal("stream allowed", i)
		}
		switch i {
		case 0:
			write("region.json", valid)
			expect("native", true)
		case 1:
			if v := c.replay.status().Effective; len(v) != 1 || v[0] != "task" {
				t.Fatal(v)
			}
			write("policy.json", "{}")
			expect("", true)
			write("policy.json", `{"server":["native"],"set":["native"]}`)
			expect("native", true)
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
