package gate

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"slices"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

// PutLocalProject sends one requested digest through the normal sync.put
// registration, attachment, block verification and VM delivery. A project
// transaction owns the reservation. No station folder pathname is involved.
func (r *Replay) PutLocalProject(ctx context.Context, seq uint64, project, id, digest string, data []byte) ([]string, error) {
	bad := errors.New("项目内容传输无效")
	// AttachLocal does not install a public control service. Only this
	// bounded helper may obtain a lease for the anonymous pipe workers.
	if r.control != nil || r.peer == nil || !r.State.Paired {
		return nil, bad
	}
	allowed := func() bool {
		st := r.LocalStatus()
		return st.Online && !st.Paused && st.VMState == "running" && st.VMFilesSupported && st.VMSyncSupported &&
			slices.Contains(st.Effective, "task") && slices.Contains(st.Effective, "native")
	}
	size := int64(len(data))
	want := vmproto.ProjectSyncRequest{Op: "want", Project: project, ID: id, Hash: digest}
	if seq == 0 || ctx.Err() != nil || !allowed() || want.Validate() != nil || size <= vmproto.MaxSyncInline || size > LocalAttachmentLimit || fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		return nil, bad
	}
	m, err := proto.NewMsg("sync.put", seq, uploadRequest{Project: project, ID: id, Hash: digest, Size: size})
	if err != nil {
		return nil, err
	}
	trace := []string{m.T}
	if !r.window.allow() {
		return trace, ErrLocalBusy
	}
	response, err := r.registerProjectTransfer(ctx, m, r.LocalStatus())
	if err != nil {
		return trace, err
	}
	var grant struct {
		Xfer         string
		Chunk, Conns int
		Z            []string
	}
	count := station.Blocks(size)
	if response.ID != seq || response.T != "reply" || station.DecodeStrict(response.Body, &grant) != nil ||
		grant.Xfer == "" || grant.Chunk != station.ChunkSize || grant.Conns != station.Connections(count) {
		return trace, bad
	}
	// A cancellation before the first attachment leaves an unjoined
	// reservation. Release only this digest's token, even if another upload
	// is preparing a second file in the same project transaction.
	defer r.transfers.abandonProject(grant.Xfer)
	blocks := make([]int, count)
	for i := range blocks {
		blocks[i] = i
	}
	compress := slices.Contains(grant.Z, "zlib")
	send := func(ctx context.Context, c net.Conn, i int) error {
		start := i * station.ChunkSize
		return sendLocalChunk(ctx, c, i, data[start:start+station.ChunkLength(size, i)], compress)
	}
	finish := func(ctx context.Context, c net.Conn) error {
		trace = append(trace, "commit")
		reply, err := localFolderExchange(ctx, c, "commit", struct{}{}, nil, "ok")
		if err != nil {
			return err
		}
		return station.DecodeStrict(reply.Body, &struct{}{})
	}
	err = runStreamWorkers(ctx, grant.Xfer, grant.Conns, blocks, "chunk", &trace, send, finish, r.localFolderLane, allowed)
	return trace, err
}

func (t *transfers) abandonProject(token string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if u := t.slots[token]; u != nil && u.folder == "" && u.joined == 0 {
		delete(t.slots, token)
	}
}
