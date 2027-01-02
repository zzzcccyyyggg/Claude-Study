package gate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

func TestFolderAccountingUploadShortWrite(t *testing.T) {
	var meter folderMeter
	pc, gate := net.Pipe()
	defer pc.Close()
	defer gate.Close()
	pc.SetDeadline(time.Now().Add(3 * time.Second))
	receiver, finish := meter.receiveUpload(t.Context(), gate, nil)
	body := bytes.Repeat([]byte("u"), 8192)
	n, err := pc.Write(body)
	if err != nil || n != len(body) {
		finish()
		t.Fatal(n, err)
	}
	buf := make([]byte, 11)
	_, err = io.ReadFull(receiver, buf)
	finish()
	if err != nil || !bytes.Equal(buf, body[:len(buf)]) || meter.bytes.Load() != int64(len(buf)) {
		t.Fatal(err, meter.bytes.Load())
	}
	t.Logf("PC read=%d station decoder accepted=%d", n, meter.bytes.Load())
}

func TestFolderAccountingUploadCancelledWrite(t *testing.T) {
	for _, cause := range []string{"context", "station"} {
		t.Run(cause, func(t *testing.T) {
			var meter folderMeter
			pc, gate := net.Pipe()
			defer pc.Close()
			defer gate.Close()
			pc.SetDeadline(time.Now().Add(3 * time.Second))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			closed := make(chan struct{})
			receiver, finish := meter.receiveUpload(ctx, gate, closed)
			// A full copy buffer is already waiting for the receiver. Stop
			// between reading the first part and asking for the second.
			body := bytes.Repeat([]byte("b"), 64<<10)
			if n, err := pc.Write(body); err != nil || n != len(body) {
				finish()
				t.Fatal(n, err)
			}
			prefix := make([]byte, 21)
			if _, err := io.ReadFull(receiver, prefix); err != nil {
				finish()
				t.Fatal(err)
			}
			if cause == "context" {
				cancel()
			} else {
				close(closed)
			}
			n, err := receiver.Read(prefix)
			finish()
			if n != 0 || err == nil || meter.bytes.Load() != int64(len(prefix)) {
				t.Fatal("accepted queued data after cancellation", n, err, meter.bytes.Load())
			}
		})
	}
}

// Stop after a successful PC read, before that read can be handed over to
// the station decoder. No wall clock ordering between the two peers is needed.
type heldUploadConn struct {
	net.Conn
	before int
	held   chan int
	resume <-chan struct{}
}

func (c *heldUploadConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 && c.before == 0 {
		c.held <- n
		<-c.resume
	}
	c.before -= n
	return n, err
}

func TestFolderAccountingUploadCutoff(t *testing.T) {
	for _, prefix := range []int{0, 11} {
		t.Run(fmt.Sprintf("prefix-%d", prefix), func(t *testing.T) {
			c, peer := testControlPeer(t)
			const token = "station-cutoff"
			body := bytes.Repeat([]byte("z"), station.InlineBytes+1)
			trackAccountFile(t, c, token, "put", int64(len(body)), 1)
			old := proto.XferStat{Kind: "get", Bytes: 42}
			c.replay.peer.mu.Lock()
			c.replay.peer.lastXfer = &old
			c.replay.peer.mu.Unlock()
			m, err := proto.NewMsg("chunk", 0, proto.ChunkHdr{I: 0, Sha256: fmt.Sprintf("%x", sha256.Sum256(body))})
			if err != nil {
				t.Fatal(err)
			}
			var frame bytes.Buffer
			if err := proto.WriteMsg(&frame, m); err != nil {
				t.Fatal(err)
			}
			frame.Write(body)
			want, pending := 0, 4
			if prefix != 0 {
				want, pending = frame.Len()-len(body)+prefix, 23
			}
			a, pc := net.Pipe()
			defer a.Close()
			defer pc.Close()
			pc.SetDeadline(time.Now().Add(5 * time.Second))
			ctx, resume := context.WithCancel(t.Context())
			defer resume()
			held := &heldUploadConn{Conn: a, before: want, held: make(chan int, 1), resume: ctx.Done()}
			attach, err := proto.NewMsg("xfer.pc", 0, proto.XferAttach{Xfer: token})
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				c.serveXfer(t.Context(), held, attach)
			}()
			if want > 0 {
				if _, err := pc.Write(frame.Next(want)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := pc.Write(frame.Next(pending)); err != nil {
				t.Fatal(err)
			}
			select {
			case n := <-held.held:
				if n != pending {
					t.Fatal("wrong held read", n)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("no in-flight read")
			}
			peer.Close()
			select {
			case <-c.replay.peer.sess.Done():
			case <-time.After(3 * time.Second):
				t.Fatal("station session still open")
			}
			pc.Close()
			resume()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("upload did not stop")
			}
			// A disconnected station is no longer visible through pc status.
			// Inspect the same saved reading that an online status would use.
			c.replay.peer.mu.Lock()
			stat := c.replay.peer.lastXfer
			c.replay.peer.mu.Unlock()
			t.Logf("PC read=%d accepted=%d in-flight=%d last_xfer=%+v", want+pending, want, pending, stat)
			if stat == nil || want == 0 && *stat != old || want > 0 && (stat.Kind != "put" || stat.Bytes != int64(want)) {
				t.Fatalf("counted bytes read after station loss: %+v", stat)
			}
		})
	}
}
