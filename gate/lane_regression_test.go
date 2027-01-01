package gate

import (
	"context"
	"strings"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

// A put split into more than one station frame must stop between frames
// if its grant disappears. The temporary file still needs a release.
func TestRevocationBetweenFolderFrames(t *testing.T) {
	c, peer := testControlPeer(t)
	c.delivery = &policyDelivery{}
	c.delivery.published(proto.Policy{Allowed: []string{"task"}})
	r := c.replay
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	token := strings.Repeat("a", 32)
	done := make(chan error, 1)
	go func() {
		err := r.sendBlock(ctx, token, 0, make([]byte, station.FileFrame+1), strings.Repeat("0", 64))
		r.releaseFolder(token)
		done <- err
	}()
	first := mustRead(t, peer)
	var part station.FileSlice
	if first.T != "fixture.folder" || first.Decode(&part) != nil || part.Op != "write" || len(part.Data) != station.FileFrame {
		t.Fatal(first.T, part.Op, len(part.Data))
	}
	c.delivery.published(proto.Policy{})
	mustSend(t, peer, "reply", first.ID, struct{}{})
	next := mustRead(t, peer)
	if next.Decode(&part) != nil || part.Op != "release" || next.ID == first.ID || part.Xfer != token {
		t.Fatal(next.T, part.Op, next.ID)
	}
	mustSend(t, peer, "reply", next.ID, struct{}{})
	if err := <-done; err == nil || err.Error() != "文件传输不可用" {
		t.Fatal(err)
	}
}

// After a policy file has restored native, a previous sync upload must
// still wait for the corresponding policy write before a commit.
func TestPendingRegrantBlocksSyncLane(t *testing.T) {
	c, _ := testControlPeer(t)
	c.delivery = &policyDelivery{}
	c.delivery.published(proto.Policy{Allowed: []string{"task"}})
	r := c.replay
	r.peer.mu.Lock()
	r.peer.sess.Caps = append(r.peer.sess.Caps, "vm-project-sync")
	r.peer.status.VMState = "running"
	r.peer.mu.Unlock()
	if !r.status().VMSyncSupported {
		t.Fatal("missing sync capability")
	}
	id, err := r.transfers.newXfer(uploadRequest{ID: "test", Size: transferChunk + 1, Hash: strings.Repeat("0", 64)}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	pc, done := controlConn(t, c)
	mustSend(t, pc, "xfer.pc", 0, proto.XferAttach{Xfer: id})
	mustSend(t, pc, "commit", 0, struct{}{})
	v := mustRead(t, pc)
	var refusal proto.ErrorBody
	if v.T != "error" || v.Decode(&refusal) != nil || refusal.Msg != "同步不可用" {
		t.Fatal(v, refusal)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("lane stuck")
	}
	if len(r.transfers.slots) != 0 {
		t.Fatal("leaked lane")
	}
}

func TestForwardIDWrapSkipsPending(t *testing.T) {
	c, peer := testControlPeer(t)
	first, _ := controlConn(t, c)
	second, _ := controlConn(t, c)
	mustSend(t, first, "jobs", 37, 1)
	a := mustRead(t, peer)
	g := c.replay.peer
	g.mu.Lock()
	g.nextID = ^uint64(0)
	g.mu.Unlock()
	mustSend(t, second, "jobs", 37, 2)
	b := mustRead(t, peer)
	if a.ID != 1 || b.ID != 2 {
		t.Fatal(a.ID, b.ID)
	}
	mustSend(t, peer, "reply", b.ID, 2)
	mustSend(t, peer, "reply", a.ID, 1)
	var n int
	if m := mustRead(t, first); m.ID != 37 || m.Decode(&n) != nil || n != 1 {
		t.Fatal(m)
	}
	if m := mustRead(t, second); m.ID != 37 || m.Decode(&n) != nil || n != 2 {
		t.Fatal(m)
	}
}
