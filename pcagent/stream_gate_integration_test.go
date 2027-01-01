package pcagent_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
	"wscompute/gate"
	"wscompute/pcagent"
	"wscompute/proto"
)

// TestUnixGateStreamIntegration exercises the two packages on a real local
// Unix socket. The dial function is deliberately injected so this test does
// not weaken pc-agent's deployment-path and peer-credential checks. Those
// checks remain covered by the Linux unit tests and the command-level probe.
func TestUnixGateStreamIntegration(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dir := t.TempDir()
	socket := filepath.Join(dir, "gate.integration.sock")
	native := []string{"native"}
	r := &gate.Replay{State: gate.Snapshot{
		Policy: gate.PolicyFile{Server: native, Set: native},
		Station: &proto.StationStatus{
			Tiers:   native,
			VMState: "running",
		},
		Caps:   []string{"stream", "workspace-region"},
		Paired: true,
	}}

	gateDone := make(chan error, 1)
	go func() { gateDone <- r.ServeLocal(ctx, socket, nil) }()
	waitForPath(t, socket)

	clientDone := make(chan error, 1)
	go func() {
		dial := func(ctx context.Context, name string, _ uint32) (net.Conn, error) {
			return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", name)
		}
		clientDone <- pcagent.RunWithDial(ctx, socket, 0, dial)
	}()

	deadline := time.Now().Add(3 * time.Second)
	for !r.LocalStatus().StreamConnected {
		if time.Now().After(deadline) {
			t.Fatalf("stream did not become connected: %+v", r.LocalStatus())
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-clientDone:
		if err != nil {
			t.Fatalf("pc-agent stream returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pc-agent stream did not stop after cancellation")
	}
	select {
	case err := <-gateDone:
		if err != nil {
			t.Fatalf("gate ServeLocal returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("gate ServeLocal did not stop after cancellation")
	}
	if _, err := os.Lstat(socket); !os.IsNotExist(err) {
		t.Fatalf("gate socket was not cleaned up, err=%v", err)
	}
}

func waitForPath(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Lstat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
