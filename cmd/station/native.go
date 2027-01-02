package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"
	"wscompute/mux"
	"wscompute/proto"
	"wscompute/station"
)

// The offline adapter mirrors the public request format on the inside of the
// desktop. Its framing is test infrastructure, not a claim about native vsock.
var capabilities = []string{"stream", "workspace-region", "vm-project-sync", "vm-exec", "vm-toolchain", "vm-port", "vm-desktop-open", "vm-files"}

func pipeLink(in io.Reader, out io.Writer) net.Conn {
	a, b := net.Pipe()
	go func() { io.Copy(b, in); b.Close() }()
	go func() { io.Copy(out, b); b.Close() }()
	return a
}
func inheritedPipe(s string) (*os.File, error) {
	n, e := strconv.ParseUint(s, 10, strconv.IntSize)
	if e != nil || n < 3 {
		return nil, errors.New("bad guest pipe")
	}
	f := os.NewFile(uintptr(n), "offline-guest")
	if f == nil {
		return nil, errors.New("invalid guest handle")
	}
	info, e := f.Stat()
	if e != nil || info.Mode()&os.ModeNamedPipe == 0 {
		f.Close()
		return nil, errors.New("guest transport must be an inherited pipe")
	}
	return f, nil
}

type nativeLink struct {
	session       *proto.Session
	streams       *mux.Session
	copies        map[string]context.CancelFunc
	mu            sync.Mutex
	state         proto.StationStatus
	pending       map[uint64]string
	offline       bool
	policyApplied <-chan struct{}
	fixture       *zoneVMGuest // local scheduling only, absent on inherited pipes
}

// The station loop is the sole policy writer. The in-process guest processes
// control and file streams independently, so wait for it to apply the grant
// before dispatching another operation. No new message goes over the wire.
func (n *nativeLink) applyPolicy(m proto.Msg) error {
	if err := n.session.Send(m); err != nil || n.policyApplied == nil {
		return err
	}
	select {
	case <-n.policyApplied:
		return nil
	case <-n.session.Done():
		return net.ErrClosed
	case <-time.After(5 * time.Second):
		return errors.New("local guest policy timed out")
	}
}

func connectNative(c net.Conn) (*nativeLink, error) {
	n, e := proto.Handshake(c, proto.Hello{Role: "gate", Min: 1, Max: 1, Caps: capabilities}, 30*time.Second)
	if e != nil {
		return nil, e
	}
	if n.Peer.Role != "station" {
		return nil, errors.New("unexpected guest adapter")
	}
	s := proto.NewSession(c, n, 5*time.Second, 40*time.Second)
	first, e := s.Recv()
	if e != nil {
		s.Close()
		return nil, e
	}
	link := &nativeLink{session: s, pending: map[uint64]string{}}
	if first.T != "station.status" || !link.apply(first) {
		s.Close()
		return nil, errors.New("missing initial guest state")
	}
	return link, nil
}

// validStationStatus keeps a malformed guest receipt from replacing the last
// good state.  The VM state itself is checked by apply.  Numeric fields use the
// same bounded ranges as the station telemetry projection.  Zero remains
// accepted for optional workload fields in older station fixtures.
func validStationStatus(st proto.StationStatus) bool {
	if st.Queue < 0 || int64(st.Queue) > 1<<53 || st.UsedMB < 0 || st.UsedMB > 1<<53 ||
		st.LimitMB < 0 || st.LimitMB > 1<<53 || st.LimitMB > 0 && st.UsedMB > st.LimitMB {
		return false
	}
	if st.Workload == nil {
		return true
	}
	w := st.Workload
	if w.MaxJobs < 0 || w.MaxJobs > 16 || w.CPUPercent < 0 || w.CPUPercent > 100 ||
		w.MemoryMB < 0 || w.MemoryMB > 1<<20 || w.MaxJobs > 0 && w.MaxJobs < 1 ||
		w.CPUPercent > 0 && w.CPUPercent < 10 || w.MemoryMB > 0 && w.MemoryMB < 512 ||
		len(w.Running) > 24 {
		return false
	}
	seen := make(map[string]struct{}, len(w.Running))
	for _, job := range w.Running {
		if !utf8.ValidString(job.ID) || !utf8.ValidString(job.Task) || len(job.ID) > 256 || len(job.Task) > 256 {
			return false
		}
		if job.ID == "" {
			return false
		}
		if _, ok := seen[job.ID]; ok {
			return false
		}
		seen[job.ID] = struct{}{}
		if job.State != "" && job.State != "running" && job.State != "cancelling" {
			return false
		}
	}
	return true
}

func (n *nativeLink) apply(m proto.Msg) bool {
	var st proto.StationStatus
	if m.T != "station.status" || m.ID != 0 || m.Decode(&st) != nil {
		return false
	}
	switch st.VMState {
	case "off", "starting", "configuring", "running", "stopping", "error":
	default:
		return false
	}
	if !validStationStatus(st) {
		return false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.offline {
		return false
	}
	n.state = st
	if !n.availableLocked() || st.VMState != "running" {
		n.cancelLocked()
	}
	return true
}
func (n *nativeLink) overlay(st *proto.StationStatus) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.offline {
		st.VMState = "error"
		return
	}
	if !n.availableLocked() {
		st.VMState = "off"
		return
	}
	st.Tiers = append(st.Tiers, "native")
	st.VMState = n.state.VMState
	st.VMDesktopConnected = n.state.VMDesktopConnected
	st.VMWebSharing = n.state.VMWebSharing
	if n.state.Workload != nil {
		st.Workload.Running = append(st.Workload.Running, n.state.Workload.Running...)
	}
}
func (n *nativeLink) reserve(m proto.Msg) (string, string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.availableLocked() {
		return "offline", "虚拟机代理不可用"
	}
	if m.ID == 0 || n.pending[m.ID] != "" {
		return "badrequest", "请求编号重复或无效"
	}
	switch m.T {
	case "vm.stop":
		if len(n.copies) != 0 {
			return "busy", "虚拟机正在使用，请稍后重试"
		}
	case "vm.ensure", "jobs", "exec.read":
	case "wait", "cancel":
		if station.UsesFixedQueue(m) {
			return "badrequest", "任务编号无效"
		}
	case "sync.project", "exec", "toolchain", "vm.desktop.open":
		if n.state.VMState != "running" {
			return "vm_off", "虚拟机尚未就绪"
		}
	default:
		return "disabled", "未启用此操作"
	}
	if len(n.pending) >= 64 {
		return "busy", "虚拟机请求过多"
	}
	n.pending[m.ID] = m.T
	return "", ""
}
func (n *nativeLink) take(id uint64) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	op := n.pending[id]
	delete(n.pending, id)
	return op
}
func (n *nativeLink) disconnect() map[uint64]string {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.offline = true
	n.cancelLocked()
	active := n.pending
	n.pending = map[uint64]string{}
	return active
}
func sendFailure(dst *proto.Session, id uint64, code, reason string) error {
	m, e := proto.NewMsg("error", id, proto.ErrorBody{Code: code, Msg: reason})
	if e != nil {
		return e
	}
	return dst.Send(m)
}
func (n *nativeLink) forward(dst *proto.Session, m proto.Msg) error {
	if code, msg := n.reserve(m); code != "" {
		return sendFailure(dst, m.ID, code, msg)
	}
	if e := n.session.Send(m); e != nil {
		n.session.Close()
		if n.take(m.ID) != "" {
			return sendFailure(dst, m.ID, "offline", "虚拟机连接已断开")
		}
	}
	return nil
}

// Consume status and replies in the order sent by the VM. In particular, a
// successful vm.ensure cannot overtake the transition to running.
func (n *nativeLink) pump(dst *proto.Session, publish func() error, jobs func() []station.JobSummary) error {
	defer n.session.Close()
readGuest:
	for {
		m, e := n.session.Recv()
		if e != nil {
			break
		}
		switch m.T {
		case "station.status":
			if !n.apply(m) {
				break readGuest
			}
			if e = publish(); e != nil {
				return e
			}
		case "reply", "error":
			op := n.take(m.ID)
			if op == "" {
				continue
			}
			if op == "jobs" && m.T == "reply" {
				// Decode only the public list fields before merging the two queues.
				var r station.JobsReply
				if m.Decode(&r) != nil {
					return errors.New("invalid job list")
				}
				r.Jobs = append(r.Jobs, jobs()...)
				m, e = proto.NewMsg("reply", m.ID, r)
				if e != nil {
					return e
				}
			}
			if e = dst.Send(m); e != nil {
				return e
			}
		}
	}
	pending := n.disconnect()
	if e := publish(); e != nil {
		return e
	}
	for id := range pending {
		if e := sendFailure(dst, id, "offline", "虚拟机连接已断开"); e != nil {
			return e
		}
	}
	return nil
}

func (n *nativeLink) available() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.availableLocked()
}
func (n *nativeLink) availableLocked() bool {
	return !n.offline && !n.state.Paused && slices.Contains(n.state.Tiers, "native")
}
