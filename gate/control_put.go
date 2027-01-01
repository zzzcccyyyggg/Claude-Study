package gate

import (
	"encoding/hex"
	"net"
	"strings"
	"sync"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

const pcControlIdle = 5 * time.Minute

// This classifies a PC registration for the idle timer only. The existing
// folder admission and station checks still run. The private Xfer token is
// added later, before requestTimeout sees the station-side put.
func largePCPut(m proto.Msg) bool {
	if m.T != "put" || m.ID == 0 || len(m.Body) > 8192 {
		return false
	}
	var q proto.PutReq
	if !localCheckBody(m.Body, &q, "path", "size", "sha256", "force") ||
		q.Size <= station.InlineBytes || q.Size > 65536<<30 ||
		len(q.Sha256) != 64 || strings.ToLower(q.Sha256) != q.Sha256 {
		return false
	}
	if _, err := hex.DecodeString(q.Sha256); err != nil {
		return false
	}
	rel, err := station.CleanRel(q.Path)
	return err == nil && rel == q.Path && !station.Protected(rel)
}

// A pending digest must not look like an idle client. Keep reading so a
// disconnect or another request is observed immediately. Serialize the
// transition back to idle with the next read, even for out-of-order replies.
type pcPutWait struct {
	mu      sync.Mutex
	pending int
}

func (p *pcPutWait) start() {
	p.mu.Lock()
	p.pending++
	p.mu.Unlock()
}

func (p *pcPutWait) arm(conn net.Conn) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	wait := pcControlIdle
	if p.pending > 0 {
		// Allow the station's 1805-second digest and its reply. This only
		// changes the gate's reader. The archived Python ask("put") still
		// has its own 45-second timeout.
		wait = 31 * time.Minute
	}
	return conn.SetReadDeadline(time.Now().Add(wait))
}

func (p *pcPutWait) finish(conn net.Conn) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pending--
	if p.pending == 0 {
		return conn.SetReadDeadline(time.Now().Add(pcControlIdle))
	}
	return nil
}
