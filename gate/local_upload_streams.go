package gate

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"sync"

	"wscompute/proto"
	"wscompute/station"
)

// ErrLocalStreamsBroken means the remaining blocks could not be handed to a
// live worker. A fresh explicit request may use the station's resume record.
var ErrLocalStreamsBroken = errors.New("传输连接断了，再运行一次同样的请求可以接着传")

var errStreamsNotAllowed = errors.New("文件传输不可用")

// Only loss of the local data pipe abandons one worker. Error frames,
// invalid payloads, permission changes and cancellations are terminal.
func localStreamLost(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed)
}

func (r *Replay) runLocalStreams(ctx context.Context, token string, conns int, missing []int, op string, trace *[]string,
	block func(context.Context, net.Conn, int) error, finish func(context.Context, net.Conn) error) error {
	return runStreamWorkers(ctx, token, conns, missing, op, trace, block, finish, r.localFolderLane,
		func() bool { return folderAllowed(r.control.ready(r.status())) })
}

// runStreamWorkers opens the negotiated PC lanes and gives their workers
// one FIFO. An idle worker exits, leaving its connection open for the final
// operation. Never redial a broken lane or resend an ambiguous commit.
func runStreamWorkers(ctx context.Context, token string, conns int, missing []int, op string, trace *[]string,
	block func(context.Context, net.Conn, int) error, finish func(context.Context, net.Conn) error,
	open func(context.Context) (net.Conn, func()), allowed func() bool) error {
	if conns < 1 || conns > station.MaxConnections || token == "" || (op != "chunk" && op != "want") {
		return errors.New("分块传输登记无效")
	}
	workCtx, cancel := context.WithCancel(ctx)
	lanes := make([]net.Conn, conns)
	stops := make([]func(), 0, conns)
	defer func() {
		// Cancel all peer handlers before joining any of them. A handler
		// may still be waiting for a VM slice response on another lane.
		cancel()
		for _, stop := range stops {
			stop()
		}
	}()
	for n := range lanes {
		if err := ctx.Err(); err != nil {
			return err
		}
		attach, err := proto.NewMsg("xfer.pc", 0, proto.XferAttach{Xfer: token, N: n})
		if err != nil {
			return err
		}
		c, stop := open(workCtx)
		stops = append(stops, stop)
		*trace = append(*trace, attach.T)
		if err = proto.WriteMsg(c, attach); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !localStreamLost(err) {
				return err
			}
			c.Close()
			continue
		}
		lanes[n] = c
	}
	todo := slices.Clone(missing)
	var lock sync.Mutex
	var fatal error
	var workers sync.WaitGroup
	for n, c := range lanes {
		if c == nil {
			continue
		}
		workers.Go(func() {
			for {
				lock.Lock()
				if fatal != nil || len(todo) == 0 || ctx.Err() != nil {
					lock.Unlock()
					return
				}
				i := todo[0]
				todo = todo[1:]
				*trace = append(*trace, op)
				lock.Unlock()
				err := block(workCtx, c, i)
				if err == nil {
					continue
				}
				lock.Lock()
				if fatal == nil && ctx.Err() == nil {
					if localStreamLost(err) {
						todo = append(todo, i)
						lanes[n] = nil
					} else {
						fatal = err
						cancel()
					}
				}
				lock.Unlock()
				c.Close()
				return
			}
		})
	}
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	if fatal != nil {
		return fatal
	}
	if len(todo) > 0 {
		return ErrLocalStreamsBroken
	}
	for _, c := range lanes {
		if c != nil {
			if !allowed() {
				return errStreamsNotAllowed
			}
			return finish(workCtx, c)
		}
	}
	return ErrLocalStreamsBroken
}
