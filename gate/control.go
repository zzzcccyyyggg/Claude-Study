package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"wscompute/proto"
	"wscompute/vmproto"
)

var workspaceAccount = regexp.MustCompile("^(ws[0-9]{2,3})c$")

func WorkspaceOf(account string) (string, error) {
	m := workspaceAccount.FindStringSubmatch(account)
	if m == nil {
		return "", fmt.Errorf("gate: %q is not a compute account", account)
	}
	return m[1], nil
}

func stationSlot(label string) int {
	switch label {
	case "compute-station":
		return 1
	case "compute-station-2":
		return 2
	case "compute-station-3":
		return 3
	}
	return 0
}

// The replay only claims a fresh path. Take the slot lock around publication,
// not around the lifetime of a connection or around the other station slots.
func listenSock(name string, gid int) (*controlListener, error) {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name {
		return nil, errors.New("expected an absolute socket path")
	}
	unlock, err := gateFileLock(name)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, err := os.Lstat(name); !os.IsNotExist(err) {
		return nil, errors.New("socket path already in use")
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		return nil, err
	}
	l.SetUnlinkOnClose(false)
	info, err := os.Lstat(name)
	if err != nil {
		l.Close()
		return nil, err
	}
	c := &controlListener{UnixListener: l, path: name, inode: info}
	if err = publishSocket(c, gid); err != nil {
		// Already holding the lock. Do not call Close, which acquires it again.
		l.Close()
		c.removeOwned()
		return nil, err
	}
	return c, nil
}
func (l *controlListener) Close() error {
	err := l.UnixListener.Close()
	unlock, lockErr := gateFileLock(l.path)
	if lockErr != nil {
		return errors.Join(err, lockErr)
	}
	defer unlock()
	return errors.Join(err, l.removeOwned())
}

func (l *controlListener) removeOwned() error {
	if now, e := os.Lstat(l.path); e == nil && os.SameFile(now, l.inode) {
		if e = os.Remove(l.path); !os.IsNotExist(e) {
			return e
		}
	}
	return nil
}

// Traffic records structural metadata for the offline comparison. File contents,
// command arguments, and job output are deliberately left out.
type Traffic struct {
	Request      string `json:"request"`
	Response     string `json:"response"`
	Op           string `json:"op,omitempty"`
	Entries      int    `json:"entries,omitempty"`
	Items        int    `json:"items,omitempty"`
	Offset       *int64 `json:"offset,omitempty"`
	Lane         *int   `json:"lane,omitempty"`
	Bytes        int    `json:"bytes,omitempty"`
	Final        bool   `json:"final,omitempty"`
	ID           uint64 `json:"id,omitempty"`
	CommitFields string `json:"commit_fields,omitempty"`
	// Seq is assigned by the gate immediately before an event reaches the
	// audit callback. It is monotonic for one local gate listener and is
	// intentionally separate from the request ID, which may repeat.
	Seq uint64 `json:"seq,omitempty"`
}

func summarize(m, reply proto.Msg) Traffic {
	var q struct {
		Op      string
		Entries []json.RawMessage
		Offset  *int64
	}
	var out struct{ Items []json.RawMessage }
	if m.T == "sync.project" || m.T == "exec.read" || m.T == "port" || m.T == "toolchain" {
		_ = m.Decode(&q)
		_ = reply.Decode(&out)
	}
	t := Traffic{Request: m.T, Response: reply.T, Op: auditOperation(m.T, q.Op), Entries: len(q.Entries), Items: len(out.Items), Offset: q.Offset, ID: m.ID}
	if m.T == "sync.project" && q.Op == "commit" && reply.T == "reply" && reply.ID == m.ID {
		t.CommitFields = auditCommitFields(reply.Body)
	}
	return t
}

// Record the shape of a matched local receipt, never its directory name.
// This observation does not acknowledge a transaction for either peer.
func auditCommitFields(body []byte) string {
	result, err := vmproto.DecodeProjectCommitReply(body)
	if err != nil {
		return ""
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return ""
	}
	if fields["done"] != nil {
		if result.BackupDir != "" {
			return "done+backup_dir"
		}
		return "done"
	}
	if result.BackupDir != "" {
		return "backup_dir"
	}
	return "empty"
}

// auditOperation keeps the small operation vocabulary useful for diagnostics
// while preventing an unvalidated request field from becoming an audit log
// sink. Unknown values are represented by a fixed marker. File names,
// credentials and command arguments never belong in Traffic.
func auditOperation(kind, op string) string {
	if op == "" {
		return ""
	}
	allowed := map[string][]string{
		"sync.project": {"begin", "plan", "manifest", "want", "blob", "commit", "abort", "xfer.blob"},
		"port":         {"list", "open", "close"},
		"toolchain":    {"list", "add", "apt", "rm", "owner-apt-remove"},
	}
	if slices.Contains(allowed[kind], op) {
		return op
	}
	return "unknown"
}

var auditMessageName = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)

// sanitizeTraffic is the final boundary before an audit callback. Most
// events come from summarize, but transfer progress is also emitted from
// fixed local paths. Keeping one final sanitizer prevents a future path from
// accidentally turning a request field into a log sink.
func sanitizeTraffic(t Traffic) Traffic {
	// Sequence numbers are assigned only by emitTraffic after this boundary.
	// Do not let a manually constructed event choose its audit position.
	t.Seq = 0
	if !auditMessageName.MatchString(t.Request) {
		t.Request = "unknown"
	}
	if !auditMessageName.MatchString(t.Response) {
		t.Response = "unknown"
	}
	switch t.Request {
	case "sync.project", "port", "toolchain":
		t.Op = auditOperation(t.Request, t.Op)
	case "xfer.pc":
		if t.Op != "" && t.Op != "put" && t.Op != "get" {
			t.Op = "unknown"
		}
	case "chunk":
		if t.Op != "" && t.Op != "raw" && t.Op != "zlib" {
			t.Op = "unknown"
		}
	default:
		if t.Op != "" {
			t.Op = "unknown"
		}
	}
	if t.Request != "sync.project" || t.Op != "commit" || t.Response != "reply" ||
		!slices.Contains([]string{"empty", "backup_dir", "done", "done+backup_dir"}, t.CommitFields) {
		t.CommitFields = ""
	}
	if t.Entries < 0 {
		t.Entries = 0
	}
	if t.Items < 0 {
		t.Items = 0
	}
	if t.Bytes < 0 {
		t.Bytes = 0
	}
	if t.Offset != nil && *t.Offset < 0 {
		t.Offset = nil
	}
	return t
}

// This local fixture owns the PC side of the stream until EOF. It records
// actual attachment and disconnection. It never bridges to another network.
type control struct {
	replay   *Replay
	emit     func(Traffic)
	mu       sync.Mutex
	attached bool
	ports    *portEpoch
	delivery *policyDelivery
	auditSeq atomic.Uint64
}

func (c *control) emitTraffic(t Traffic) {
	if c.emit != nil {
		t = sanitizeTraffic(t)
		t.Seq = c.auditSeq.Add(1)
		c.emit(t)
	}
}

func (c *control) openWorkspaceStream(m proto.Msg) (proto.Msg, error) {
	fail := func(code, reason string) (proto.Msg, error) {
		return proto.NewMsg("error", m.ID, proto.ErrorBody{Code: code, Msg: reason})
	}
	var body map[string]json.RawMessage
	if m.ID == 0 || m.Decode(&body) != nil || body == nil || len(body) != 0 {
		return fail("badrequest", "流连接请求无效")
	}
	st := c.ready(c.replay.status())
	if !c.delivery.canStream() || !st.Online || !st.StreamSupported || st.Paused || !slices.Contains(st.Effective, "native") {
		return fail("disabled", "③、配对或地区设置未就绪")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.attached {
		return fail("busy", "这套隔离区已有流连接")
	}
	c.attached = true
	return proto.NewMsg("reply", m.ID, struct{}{})
}
func (c *control) active() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.attached && (c.delivery == nil || c.ports != nil && c.delivery.canStream())
}

// The PC reads/writes multiplexed frames only after the stream admission
// reply. A cancelled stream cannot be revived by a later station.status.
func (c *control) serveStream(ctx context.Context, conn net.Conn, m proto.Msg) {
	resp, err := c.openWorkspaceStream(m)
	if err != nil {
		return
	}
	if resp.T == "reply" {
		epoch := newPortEpoch(conn)
		life, cancel := context.WithCancel(ctx)
		peer := c.replay.peer
		ws := &workspaceStream{ctx: life, cancel: cancel, active: true}
		defer func() {
			epoch.finish()
			cancel()
			if peer != nil {
				peer.mu.Lock()
				if peer.stream == ws {
					peer.stream = nil
				}
				peer.mu.Unlock()
			}
			c.mu.Lock()
			c.ports = nil
			c.attached = false
			c.mu.Unlock()
		}()
		if peer != nil {
			// Recheck while registering under the same lock used by stationLoop.
			// A pause between the initial status snapshot and here must win.
			allowed := peer.streamAllowed()
			peer.mu.Lock()
			ok := allowed && c.delivery.canStream() && peer.status != nil && !peer.status.Paused && slices.Contains(peer.status.Tiers, "native")
			if ok {
				peer.stream = ws
			}
			peer.mu.Unlock()
			if !ok {
				resp, err = proto.NewMsg("error", m.ID, proto.ErrorBody{Code: "disabled", Msg: "③、配对或地区设置未就绪"})
				if err != nil {
					return
				}
			}
		}
		if resp.T == "reply" {
			stop := context.AfterFunc(life, func() { conn.Close() })
			defer stop()
			c.mu.Lock()
			c.ports = epoch
			c.mu.Unlock()
		}
	}
	c.emitTraffic(summarize(m, resp))
	if proto.WriteMsg(conn, resp) != nil || resp.T != "reply" || conn.SetDeadline(time.Time{}) != nil {
		return
	}
	c.epoch().read()
}

const pcInFlight = 16

func (c *control) servePc(ctx context.Context, conn net.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer conn.Close()
	defer cancel()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	slots := make(chan struct{}, pcInFlight)
	var puts pcPutWait
	var writes sync.Mutex
	respond := func(m, resp proto.Msg, err error, waited bool) bool {
		writes.Lock()
		defer writes.Unlock()
		if ctx.Err() != nil {
			return false
		}
		if err == nil {
			c.emitTraffic(summarize(m, resp))
		}
		// Reads can continue during a long duplicate check. Only the
		// serialized writer sets the deadline for this specific reply.
		if err == nil {
			budget := pcControlIdle
			if waited {
				budget = 5 * time.Second
			}
			err = conn.SetWriteDeadline(time.Now().Add(budget))
		}
		if err != nil || proto.WriteMsg(conn, resp) != nil {
			cancel()
			return false
		}
		return true
	}
	run := func(m proto.Msg, waited bool) {
		defer func() { <-slots }()
		resp, err := c.replay.dispatch(ctx, m)
		respond(m, resp, err, waited)
	}
	// The first frame can hand this connection over to a stream or lane.
	if conn.SetDeadline(time.Now().Add(pcControlIdle)) != nil {
		return
	}
	for first := true; ; first = false {
		if !first && puts.arm(conn) != nil {
			return
		}
		m, err := proto.ReadMsg(conn)
		if err != nil {
			return
		}
		if !c.replay.window.allow() {
			resp, err := tooManyRequests(m)
			if !respond(m, resp, err, false) || first && (m.T == "stream.pc" || m.T == "stream.station" || m.T == "xfer.pc" || m.T == "xfer.station") {
				return
			}
			continue
		}
		if first {
			switch m.T {
			case "xfer.pc":
				c.serveXfer(ctx, conn, m)
				return
			case "stream.pc":
				c.serveStream(ctx, conn, m)
				return
			}
		}
		// Status is local and never consumes a forwarding slot.
		if m.T == "status" {
			resp, err := c.replay.dispatch(ctx, m)
			if !respond(m, resp, err, false) {
				return
			}
			continue
		}
		select {
		case slots <- struct{}{}:
			if longProjectSync(m) || m.T == "vm.files.put" || m.T == "vm.files.get" {
				run(m, true)
				continue
			}
			large := largePCPut(m)
			if large {
				puts.start()
			}
			workers.Add(1)
			go func() {
				defer workers.Done()
				run(m, large)
				if large && puts.finish(conn) != nil {
					cancel()
				}
			}()
		default:
			resp, err := proto.NewMsg("error", m.ID, proto.ErrorBody{Code: "busy", Msg: "同时在途的请求太多"})
			if !respond(m, resp, err, false) {
				return
			}
		}
	}
}

func (c *control) acceptLoop(ctx context.Context, l net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		workers.Add(1)
		go func() { defer workers.Done(); c.servePc(ctx, conn) }()
	}
}

func (r *Replay) ServeLocal(ctx context.Context, name string, emit func(Traffic)) error {
	return r.ServeLocalPolicy(ctx, name, "", emit)
}

// ServeLocalPolicy follows an explicitly supplied fixture. No policy path
// means that no local deployment files are read or pushed to the station.
func (r *Replay) ServeLocalPolicy(ctx context.Context, name, policy string, emit func(Traffic)) error {
	if policy != "" && r.peer == nil {
		return errors.New("policy requires a local station")
	}
	gid, err := socketGroup(name)
	if err != nil {
		return err
	}
	l, err := listenSock(name, gid)
	if err != nil {
		return err
	}
	defer l.Close()
	c := &control{replay: r, emit: emit}
	r.CloseLocalPortStream()
	r.control = c
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if r.peer != nil {
		r.peer.controlSocket = l.inode
		r.peer.cfg.SockGID = gid
		r.peer.cfg.SockPath = name
		r.peer.cfg.PolicyPath = policy
		go func() {
			select {
			case <-ctx.Done():
			case <-r.peer.sess.Done():
				cancel()
			}
		}()
		if policy != "" {
			c.delivery = &policyDelivery{}
			done := make(chan error, 1)
			go func() {
				done <- r.peer.publishPolicy(ctx, c.delivery)
				cancel()
			}()
			listenErr := c.acceptLoop(ctx, l)
			cancel()
			err := <-done
			if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, net.ErrClosed) {
				return errors.Join(listenErr, err)
			}
			return listenErr
		}
	}
	return c.acceptLoop(ctx, l)
}
