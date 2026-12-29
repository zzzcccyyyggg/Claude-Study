package gate

import (
	"context"
	"net"
	"testing"
	"time"
	"wscompute/proto"
)

func TestRepeatedRequestsOnControlSocket(t *testing.T) {
	r := new(Replay)
	c := &control{replay: r}
	a, b := net.Pipe()
	defer b.Close()
	b.SetDeadline(time.Now().Add(3 * time.Second))
	go c.servePc(context.Background(), a)
	for i, typ := range []string{"status", "jobs", "stream.pc", "status"} {
		m, _ := proto.NewMsg(typ, uint64(i+1), struct{}{})
		if err := proto.WriteMsg(b, m); err != nil {
			t.Fatal(err)
		}
		res, err := proto.ReadMsg(b)
		if err != nil || res.ID != m.ID || (typ == "stream.pc") != (res.T == "error") {
			t.Fatal(typ, res, err)
		}
	}
}
