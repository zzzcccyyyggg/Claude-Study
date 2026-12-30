package gate

import (
	"context"
	"errors"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"
	"wscompute/mux"
	"wscompute/proto"
	"wscompute/station"
)

// This adapter plays the station control role on an anonymous test stream.
// A new workspace stream always owns a fresh set of reservations.
type portEpoch struct {
	mu      sync.Mutex
	conn    net.Conn
	next    uint32
	entries map[int]uint32
	frames  chan mux.Frame
	done    chan struct{}
	end     sync.Once
}

func newPortEpoch(conn net.Conn) *portEpoch {
	return &portEpoch{conn: conn, next: 1, entries: map[int]uint32{}, frames: make(chan mux.Frame, proto.MaxVMPorts+1), done: make(chan struct{})}
}
func (e *portEpoch) finish() { e.end.Do(func() { close(e.done) }) }
func (e *portEpoch) read() {
	defer e.finish()
	for {
		f, err := mux.ReadFrame(e.conn)
		if err != nil || f.Stream == 0 || f.Stream%2 == 0 || f.Kind != mux.Accepted && f.Kind != mux.Refused && f.Kind != mux.Fin && f.Kind != mux.Reset {
			return
		}
		select {
		case e.frames <- f:
		default:
			return
		}
	}
}

// A previously accepted registration may disappear while the control
// stream remains open. Only the operation owner changes the reservation map.
// At most eight such notifications plus a single direct reply may be queued.
func (e *portEpoch) retired(f mux.Frame) bool {
	if f.Kind != mux.Reset && f.Kind != mux.Fin {
		return false
	}
	for port, id := range e.entries {
		if id == f.Stream {
			delete(e.entries, port)
			return true
		}
	}
	return false
}
func (e *portEpoch) send(ctx context.Context, f mux.Frame) (mux.Frame, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	timeout, _ := ctx.Deadline()
	if err := e.conn.SetWriteDeadline(timeout); err != nil {
		return mux.Frame{}, err
	}
	if err := mux.WriteFrame(e.conn, f); err != nil {
		return mux.Frame{}, err
	}
	for {
		select {
		case <-ctx.Done():
			return mux.Frame{}, ctx.Err()
		case <-e.done:
			return mux.Frame{}, net.ErrClosed
		case r := <-e.frames:
			if r.Stream == f.Stream {
				return r, nil
			}
			if !e.retired(r) {
				return mux.Frame{}, mux.ErrProtocol
			}
		}
	}
}
func (e *portEpoch) apply(ctx context.Context, q proto.VMPortRequest) (proto.VMPortReply, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := proto.VMPortReply{Ports: []int{}}
	select {
	case <-e.done:
		return out, "offline"
	default:
	}
	fail := func(err error) (proto.VMPortReply, string) {
		e.conn.Close()
		if errors.Is(err, context.DeadlineExceeded) {
			return out, "timeout"
		}
		return out, "offline"
	}
	for draining := true; draining; {
		select {
		case r := <-e.frames:
			if !e.retired(r) {
				return fail(mux.ErrProtocol)
			}
		default:
			draining = false
		}
	}
	id, ok := e.entries[q.Port]
	switch {
	case q.Op == "open" && !ok:
		if len(e.entries) >= proto.MaxVMPorts {
			return out, "port_limit"
		}
		id = e.next
		if id > ^uint32(0)-2 {
			return fail(mux.ErrProtocol)
		}
		e.next += 2
		f, err := e.send(ctx, mux.Frame{Kind: mux.Open, Stream: id, Data: []byte("listen:" + strconv.Itoa(q.Port))})
		if err != nil {
			return fail(err)
		}
		if f.Kind == mux.Refused {
			if string(f.Data) == "port_limit" || string(f.Data) == "port_busy" {
				return out, string(f.Data)
			}
			return out, "offline"
		}
		if f.Kind != mux.Accepted {
			return fail(mux.ErrProtocol)
		}
		e.entries[q.Port] = id
	case q.Op == "close" && ok:
		f, err := e.send(ctx, mux.Frame{Kind: mux.Fin, Stream: id})
		if err != nil {
			return fail(err)
		}
		if f.Kind != mux.Fin && f.Kind != mux.Reset {
			return fail(mux.ErrProtocol)
		}
		delete(e.entries, q.Port)
	}
	for p := range e.entries {
		out.Ports = append(out.Ports, p)
	}
	slices.Sort(out.Ports)
	return out, ""
}
func (c *control) epoch() *portEpoch { c.mu.Lock(); defer c.mu.Unlock(); return c.ports }
func (c *control) resetPorts(ctx context.Context) {
	if c == nil {
		return
	}
	e := c.epoch()
	if e == nil {
		return
	}
	out, _ := e.apply(ctx, proto.VMPortRequest{Op: "list"})
	for _, p := range out.Ports {
		if _, err := e.apply(ctx, proto.VMPortRequest{Op: "close", Port: p}); err != "" {
			return
		}
	}
}
func (r *Replay) port(ctx context.Context, m proto.Msg, st proto.PcStatus) (proto.Msg, error) {
	fail := func(code, msg string) (proto.Msg, error) {
		return proto.NewMsg("error", m.ID, proto.ErrorBody{Code: code, Msg: msg})
	}
	var q proto.VMPortRequest
	if station.DecodeStrict(m.Body, &q) != nil || !q.Valid() {
		return fail("badrequest", "端口参数无效")
	}
	if !st.VMPortSupported || !slices.Contains(st.Effective, "native") {
		return fail("disabled", "当前不允许虚拟机端口")
	}
	if q.Op == "open" && st.VMState != "running" {
		return fail("vm_off", "虚拟机尚未就绪")
	}
	var e *portEpoch
	if r.control != nil {
		e = r.control.epoch()
	} else if g := r.peer; g != nil {
		g.mu.Lock()
		if pipe := g.localPortLocked(); pipe != nil && g.stream.ctx.Err() == nil {
			e = pipe.epoch
		}
		g.mu.Unlock()
	}
	if e == nil {
		if q.Op == "open" {
			return fail("offline", "流连接尚未就绪")
		}
		return proto.NewMsg("reply", m.ID, proto.VMPortReply{Ports: []int{}})
	}
	out, code := e.apply(ctx, q)
	if code != "" {
		msg := map[string]string{"port_limit": "最多登记 8 个端口", "port_busy": "端口已经占用", "offline": "流连接尚未就绪", "timeout": "登记超时"}
		return fail(code, msg[code])
	}
	return proto.NewMsg("reply", m.ID, out)
}
