package gate

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

// Read the region beside policy.json. Invalid or absent data is omitted.
func readWorkspaceRegion(policyPath string) *proto.WorkspaceRegion {
	data, err := os.ReadFile(filepath.Join(filepath.Dir(policyPath), "region.json"))
	var region proto.WorkspaceRegion
	if err != nil || json.Unmarshal(data, &region) != nil || !region.Valid() {
		return nil
	}
	return &region
}

func requestTimeout(m proto.Msg) time.Duration {
	switch m.T {
	case "fixture.folder":
		// Only full-file operations need the long copy deadline. Ordinary
		// slices and cancellations still have the normal request budget.
		var q station.FileSlice
		if len(m.Body) <= 512 && station.DecodeStrict(m.Body, &q) == nil && q.Xfer != "" &&
			(q.Op == "commit" || q.Op == "sum") && len(q.Data) == 0 {
			return 1805 * time.Second
		}
	case "put":
		// Checking for an existing exact copy may itself read the full file.
		var q proto.PutReq
		if len(m.Body) <= 8192 && station.DecodeStrict(m.Body, &q) == nil && q.Xfer != "" &&
			q.Size > station.InlineBytes && q.Size <= 65536<<30 && len(q.Data) == 0 {
			return 1805 * time.Second
		}
	case "vm.ensure":
		return 245 * time.Second
	case "vm.files.put", "vm.files.get":
		return 1805 * time.Second
	case "vm.stop":
		return 75 * time.Second
	case "exec.read":
		return 45 * time.Second
	}
	if longProjectSync(m) {
		return 1805 * time.Second
	}
	return 30 * time.Second
}

// An unlinked/replaced socket no longer belongs to this gate. Always inspect
// the path itself rather than following a new link at the same location.
func (g *Gate) ownsControlSocket() bool {
	if g.controlSocket == nil {
		return false
	}
	info, e := os.Lstat(g.cfg.SockPath)
	return e == nil && os.SameFile(g.controlSocket, info)
}

// A bare net.Pipe fixture has no filesystem identity and uses the replay
// snapshot. The filesystem-backed listener must retain ownership.
func (g *Gate) streamAllowed() bool {
	if g.cfg.SockPath != "" && !g.ownsControlSocket() {
		return false
	}
	if name := g.cfg.PolicyPath; name != "" {
		p := readPolicy(name)
		if !slices.Contains(intersect(p.Server, p.Set), "native") || readWorkspaceRegion(name) == nil {
			return false
		}
	}
	if g.cfg.StillValid != nil && !g.cfg.StillValid() {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.status != nil && !g.status.Paused && slices.Contains(g.status.Tiers, "native")
}

func (g *Gate) revokeStreamLocked() {
	if g.stream != nil {
		g.stream.cancel()
		if g.localPortLocked() != nil {
			g.stream = nil
		}
	}
}

func (g *Gate) failAll() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.revokeStreamLocked()
	for id, ch := range g.pending {
		delete(g.pending, id)
		close(ch)
	}
}
func (g *Gate) stationLoop() error { return g.stationLoopNotify(nil) }

// Only a disposable replay needs the signal. Do not block the reader on
// a status notification, and do not add an acknowledgement to the wire.
func (g *Gate) stationLoopNotify(changed chan<- struct{}) error {
	defer g.failAll()
	defer g.sess.Close()
	for {
		m, err := g.sess.Recv()
		if err != nil {
			return err
		}
		switch m.T {
		case "station.status":
			var status proto.StationStatus
			if err = m.Decode(&status); err != nil {
				continue
			}
			status.Tiers = clean(status.Tiers)
			status.Workload = cleanWorkload(status.Workload)
			g.mu.Lock()
			g.status = &status
			localRevoked := g.localPortLocked() != nil && (status.VMState != "running" ||
				!slices.Contains(status.Tiers, "task") || status.VMWebSharing != nil && !*status.VMWebSharing)
			if status.Paused || !slices.Contains(status.Tiers, "native") || localRevoked {
				g.revokeStreamLocked()
			}
			g.mu.Unlock()
			select {
			case changed <- struct{}{}:
			default:
			}
		case "progress":
			// A caller that opted into progress has two buffered places.
			// Coalesce while it is busy, always reserving one for the final
			// reply. Never stall status, heartbeat or unrelated requests.
			g.mu.Lock()
			if ch := g.pending[m.ID]; cap(ch) == 2 && len(ch) == 0 {
				ch <- m
			}
			g.mu.Unlock()
		case "reply", "error":
			g.mu.Lock()
			ch := g.pending[m.ID]
			delete(g.pending, m.ID)
			g.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		}
	}
}

func (g *Gate) forwardContext(ctx context.Context, m proto.Msg) (proto.Msg, error) {
	return g.forwardWithProgress(ctx, m, nil)
}

func (g *Gate) forwardWithProgress(ctx context.Context, m proto.Msg, progress func(int64) error) (proto.Msg, error) {
	fail := func(code, text string) (proto.Msg, error) {
		// Only the local data channel distinguishes an actual loss of
		// transport from a station-supplied "offline" error frame.
		if code == "offline" && ctx.Value(localUpload{}) != nil && ctx.Err() == nil {
			return proto.Msg{}, ErrLocalStreamsBroken
		}
		return proto.NewMsg("error", m.ID, proto.ErrorBody{Code: code, Msg: text})
	}
	if ctx.Err() != nil {
		return fail("offline", "流连接已关闭")
	}
	g.mu.Lock()
	if g.pending == nil {
		g.pending = make(map[uint64]chan proto.Msg)
	}
	g.nextID++
	for g.nextID == 0 || g.pending[g.nextID] != nil {
		g.nextID++
	}
	id := g.nextID
	capacity := 1
	if progress != nil {
		capacity = 2
	}
	ch := make(chan proto.Msg, capacity)
	g.pending[id] = ch
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		if g.pending[id] == ch {
			delete(g.pending, id)
		}
		g.mu.Unlock()
	}()
	sent := m
	sent.ID = id
	if err := g.sess.Send(sent); err != nil {
		return fail("offline", "算力站连接已关闭")
	}
	timeout := time.NewTimer(requestTimeout(m))
	defer timeout.Stop()
	for {
		select {
		case result, ok := <-ch:
			if !ok {
				return fail("offline", "算力站连接已关闭")
			}
			if result.T == "progress" {
				var p struct {
					Done *int64 `json:"done"`
				}
				if progress == nil || station.DecodeStrict(result.Body, &p) != nil || p.Done == nil || *p.Done < 0 {
					return fail("badreply", "文件校验进度无效")
				}
				if err := progress(*p.Done); err != nil {
					return proto.Msg{}, err
				}
				continue
			}
			result.ID = m.ID
			return result, nil
		case <-ctx.Done():
			return fail("offline", "流连接已关闭")
		case <-timeout.C:
			return fail("timeout", "本地算力站没有及时回复")
		}
	}
}

func (g *Gate) policyLoop(ctx context.Context) error {
	return g.publishPolicy(ctx, nil)
}
func (g *Gate) publishPolicy(ctx context.Context, d *policyDelivery) error {
	wait := g.cfg.PolicyEvery
	if wait <= 0 {
		wait = 5 * time.Second
	}
	tick := time.NewTicker(wait)
	defer tick.Stop()
	var last string
	for {
		p := readPolicy(g.cfg.PolicyPath)
		if g.cfg.StillValid != nil && !g.cfg.StillValid() {
			g.mu.Lock()
			g.revokeStreamLocked()
			g.mu.Unlock()
			g.sess.Close()
			return errors.New("policy no longer valid")
		}
		body := proto.Policy{Allowed: intersect(p.Server, p.Set)}
		if slices.Contains(g.sess.Caps, "workspace-region") {
			body.Region = readWorkspaceRegion(g.cfg.PolicyPath)
		}
		d.restrict(body)
		if !slices.Contains(body.Allowed, "native") || body.Region == nil || !g.ownsControlSocket() {
			g.mu.Lock()
			g.revokeStreamLocked()
			g.mu.Unlock()
		}
		m, err := proto.NewMsg("policy", 0, body)
		if err != nil {
			return err
		}
		if string(m.Body) != last {
			if err = g.sess.Send(m); err != nil {
				g.sess.Close()
				return err
			}
			d.published(body)
			last = string(m.Body)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-g.sess.Done():
			return net.ErrClosed
		case <-tick.C:
		}
	}
}
