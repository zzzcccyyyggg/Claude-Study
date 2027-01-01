package main

import (
	"encoding/json"
	"errors"
	"net"
	"os"

	"wscompute/station"
	"wscompute/vmproto"
)

const minSyncChunk = 64 << 10

var errSyncGrant = errors.New("项目传输登记无效")

// Decoding straight into [2]int would silently pad or truncate malformed
// ranges. Never skip a block unless both inclusive endpoints are explicit.
func (g *syncPutReply) UnmarshalJSON(raw []byte) error {
	fields, clean := exactPCFields(raw, "same", "done", "xfer", "conns", "chunk", "have", "z", "from")
	if !clean {
		return errSyncGrant
	}
	type wire syncPutReply
	var decoded wire
	if json.Unmarshal(raw, &decoded) != nil {
		return errSyncGrant
	}
	if !explicitTransferRanges(fields["have"], vmproto.MaxSyncFile/minSyncChunk) {
		return errSyncGrant
	}
	*g = syncPutReply(decoded)
	return nil
}

// Hash before requesting a lease. Slow storage must not occupy the gate's
// attachment deadline. Rebuild the table if the peer selects a smaller chunk.
func (b syncBlob) sendLarge(c *client, reserve func() (syncPutReply, error)) error {
	if b.size <= vmproto.MaxSyncInline || b.size > vmproto.MaxSyncFile || !syncDigest(b.hash) || c == nil || reserve == nil {
		return errSyncGrant
	}
	f, err := b.reopen()
	if err != nil {
		return err
	}
	defer f.Close()
	_, checks, _, err := b.digest(f, station.ChunkSize, true, false)
	if err != nil {
		return err
	}
	c.afterLocalRead("sync.put")
	grant, err := reserve()
	if err != nil {
		return err
	}
	if err = b.check(f); err != nil {
		return err
	}
	if grant.Same || grant.Done {
		return nil
	}
	if (c.route == "" && c.openLane == nil) || grant.Xfer == "" || grant.Chunk < minSyncChunk || grant.Conns < 1 || grant.Conns > station.MaxConnections {
		return errSyncGrant
	}
	plan, err := makeBlockPlan(b.size, grant.Chunk, grant.Z)
	if err != nil {
		return err
	}
	have := make([]bool, plan.count)
	if err = station.ExpandRanges(grant.Have, have); err != nil {
		return err
	}
	if plan.chunk != station.ChunkSize {
		_, checks, _, err = b.digest(f, plan.chunk, true, false)
		if err != nil {
			return err
		}
	}
	if len(checks) != plan.count {
		return errSyncChanged
	}
	missing, progress := plan.pending("传", have)
	err = c.fileStreams(grant.Xfer, grant.Conns, missing, func(lane net.Conn, index int) error {
		wire, err := plan.uploadChecked(lane, f, index, &checks[index])
		if err == nil {
			progress.add(plan.length(index), wire)
		}
		return err
	}, func(lane net.Conn) error {
		if err := b.check(f); err != nil {
			return err
		}
		if err := transferFrame(lane, "commit", struct{}{}); err != nil {
			return err
		}
		return receiveTransfer(lane, "ok", &struct{}{}, progress.total, progress.checking)
	})
	if err != nil {
		return err
	}
	return b.check(f)
}

// Keep the pre-registered, injected-lane API for existing callers. The
// transactional path uses sendLarge directly against its manifest stamp.
func uploadSyncLarge(path string, size int64, grant syncPutReply, open func(string, int) (net.Conn, error)) error {
	if open == nil {
		return errSyncGrant
	}
	st, err := os.Lstat(path)
	if err != nil || st.Size() != size {
		return errSyncChanged
	}
	b, _, err := scanSyncFile(path, st, false)
	if err != nil {
		return err
	}
	c := &client{openLane: open, route: defaultGate}
	return b.sendLarge(c, func() (syncPutReply, error) { return grant, nil })
}
