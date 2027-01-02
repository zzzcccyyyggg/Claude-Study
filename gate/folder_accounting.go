package gate

import (
	"context"
	"io"
	"net"
	"sync/atomic"
	"time"
)

// Only ordinary PC folder lanes use this meter. The first admitted lane
// fixes started under transfers.mu. All lanes contribute to one direction.
type folderMeter struct {
	started time.Time
	bytes   atomic.Int64
}

// In either direction, only the destination's Write result counts. A final
// partial write can still deliver data even when it returns an error.
func (m *folderMeter) write(dst io.Writer, p []byte) (int, error) {
	n, err := dst.Write(p)
	m.bytes.Add(int64(n))
	return n, err
}

type folderDownloadMeter struct {
	net.Conn
	meter *folderMeter
}

func (c *folderDownloadMeter) Write(p []byte) (int, error) {
	return c.meter.write(c.Conn, p)
}

type folderUploadWriter struct {
	dst      io.Writer
	meter    *folderMeter
	receiver *folderUploadReceiver
}

func (w folderUploadWriter) Write(p []byte) (int, error) {
	// A PC read can complete just as the receiving station disappears.
	if err := w.receiver.stopped(); err != nil {
		return 0, err
	}
	return w.meter.write(w.dst, p)
}

type folderUploadReceiver struct {
	net.Conn
	in     *io.PipeReader
	ctx    context.Context
	closed <-chan struct{}
}

func (c *folderUploadReceiver) stopped() error {
	select {
	case <-c.ctx.Done():
		return c.ctx.Err()
	case <-c.closed:
		return io.ErrClosedPipe
	default:
		return nil
	}
}

func (c *folderUploadReceiver) Read(p []byte) (int, error) {
	// A single write may span several receiver reads (frame and body).
	if err := c.stopped(); err != nil {
		return 0, err
	}
	return c.in.Read(p)
}

// The offline station's wire decoder runs inside serveFolderTransfer. Feed
// it the original framed, possibly compressed bytes over a synchronous pipe.
// This separates a PC read from bytes accepted by the decoder, before any
// conversion to fixture.folder slices. Responses still go straight to the PC.
func (m *folderMeter) receiveUpload(ctx context.Context, pc net.Conn, closed <-chan struct{}) (net.Conn, func()) {
	in, out := io.Pipe()
	receiver := &folderUploadReceiver{Conn: pc, in: in, ctx: ctx, closed: closed}
	done := make(chan struct{})
	go func() {
		defer close(done)
		w := folderUploadWriter{dst: out, meter: m, receiver: receiver}
		// Match splice's 64 KiB buffer even for WriterTo sources.
		_, err := io.CopyBuffer(w, struct{ io.Reader }{pc}, make([]byte, 64<<10))
		_ = out.CloseWithError(err)
	}()
	return receiver, func() {
		// The decoder may finish after commit or reject a frame early.
		// Unblock either side, then settle its last write before endXfer.
		_ = in.Close()
		if pc.SetReadDeadline(time.Now()) != nil {
			_ = pc.Close()
		}
		<-done
	}
}
