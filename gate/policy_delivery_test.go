package gate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
	"wscompute/proto"
)

func TestReplayGrantWaitsForPolicyWrite(t *testing.T) {
	c, station := testControlPeer(t)
	c.delivery = &policyDelivery{}
	g := c.replay.peer
	dir := t.TempDir()
	write := func(file, body string) {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	native := `{"server":["native","task"],"set":["native","task"]}`
	task := `{"server":["native","task"],"set":["task"]}`
	write("policy.json", task)
	write("region.json", `{"timezone":"Asia/Shanghai","locale":"zh_CN.UTF-8"}`)
	write("sock", "a")
	g.cfg.SockPath = filepath.Join(dir, "sock")
	info, err := os.Lstat(g.cfg.SockPath)
	if err != nil {
		t.Fatal(err)
	}
	g.controlSocket = info
	g.cfg.PolicyPath = filepath.Join(dir, "policy.json")
	g.cfg.PolicyEvery = time.Hour
	// Hold the station end of the pipe unread until admission is checked.
	push := func() func() {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		done := make(chan error, 1)
		go func() { done <- g.publishPolicy(ctx, c.delivery) }()
		return func() {
			if v := mustRead(t, station); v.T != "policy" {
				t.Fatal(v)
			}
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		}
	}
	push()()
	write("policy.json", native)
	finish := push()
	st := c.replay.status()
	if !slices.Contains(st.Effective, "native") || !slices.Equal(c.ready(st).Effective, []string{"task"}) {
		t.Fatal(st)
	}
	assertDenied := func() {
		m, _ := proto.NewMsg("vm.ensure", 1, struct{}{})
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		v, err := c.replay.dispatch(ctx, m)
		var body proto.ErrorBody
		if err != nil || v.T != "error" || v.Decode(&body) != nil || body.Code != "disabled" {
			t.Fatal(v, err)
		}
	}
	assertDenied()
	refused, _ := controlConn(t, c)
	mustSend(t, refused, "stream.pc", 1, struct{}{})
	if x := mustRead(t, refused); x.T != "error" {
		t.Fatal(x)
	}
	finish()
	pc, closed := controlConn(t, c)
	mustSend(t, pc, "stream.pc", 2, struct{}{})
	if x := mustRead(t, pc); x.T != "reply" || !c.replay.status().StreamConnected {
		t.Fatal(x)
	}
	write("policy.json", task)
	// The previous write still grants native. A fresh file denial must win.
	if c.replay.status().StreamConnected || !c.delivery.canStream() {
		t.Fatal("revocation delayed")
	}
	assertDenied()
	push()()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("stream still open")
	}
}
