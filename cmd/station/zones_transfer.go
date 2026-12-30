package main

import (
	"bytes"
	"context"
	"time"
	"wscompute/orca"
	"wscompute/workspace"
	"wscompute/wxbridge"
	"wscompute/xfer"
)

// Each turn receives a separate in/out namespace. This allows identical
// input names across unrelated conversations without exposing other files.
type turnFiles struct {
	server *xfer.Server
	client *xfer.Client
}

func (z *zoneSession) allowFiles(enable bool) error {
	if !enable {
		return z.manager.SetFileLink(z.comm, workspace.Xfer{})
	}
	state := workspace.Xfer{Enabled: true}
	if e := z.manager.SetFileLink(z.comm, state); e != nil {
		return e
	}
	state.Keyed = true
	return z.manager.SetFileLink(z.comm, state)
}

func (z *zoneSession) newTransfer(now func() time.Time) (*xfer.Server, error) {
	if z.processes {
		return z.openXfer(now)
	}
	return xfer.NewServer(now), nil
}
func (t *zoneTurn) closeTransfer() {
	if t != nil && t.channel != nil {
		_ = t.channel.server.Close()
		t.channel = nil
	}
}

func (z *zoneSession) discardTurn(id string) {
	z.releaseAssistant(z.turns[id])
	z.turns[id].closeTransfer()
	delete(z.turns, id)
}

func (z *zoneSession) newTurnFiles(t *zoneTurn) (*turnFiles, error) {
	return z.newTurnFilesAt(t, func() time.Time { return z.now })
}

func (z *zoneSession) newTurnFilesAt(t *zoneTurn, now func() time.Time) (*turnFiles, error) {
	s, e := z.newTransfer(now)
	if e != nil {
		return nil, e
	}
	return &turnFiles{server: s, client: s.Client(func() error {
		if !z.permitted(t) {
			return errNoTurn
		}
		return z.manager.AuthorizeFiles(z.comm, t.work)
	})}, nil
}
func (z *zoneSession) transport(t *zoneTurn) (*turnFiles, error) {
	if t.channel == nil {
		c, e := z.newTurnFiles(t)
		if e != nil {
			return nil, e
		}
		t.channel = c
	}
	return t.channel, nil
}

func (z *zoneSession) upload(t *zoneTurn, f wxbridge.Attachment) error {
	c, e := z.transport(t)
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := c.client.Put(ctx, f.Name, f.Data); err != nil {
		return err
	}
	content, err := c.server.Input(f.Name)
	if err != nil || !bytes.Equal(content, f.Data) {
		return errNoTurn
	}
	z.recordFile(t.peer, f.Name, "received", true)
	t.inputs = append(t.inputs, labFile{Name: f.Name, Data: content})
	return nil
}

func (z *zoneSession) publish(t *zoneTurn, f *labFile) error {
	if z.stationNameReserved(f.Name, false) {
		return errNoTurn
	}
	c, e := z.transport(t)
	if e != nil {
		return e
	}
	if err := c.server.Publish(f.Name, f.Data); err != nil {
		return err
	}
	z.supersedeClaimSource(f.Name)
	t.output = &labFile{Name: f.Name}
	t.digest = digestFile(f.Data)
	t.fileMeta = orca.FileMeta{Name: f.Name, Size: int64(len(f.Data)), ModifiedNS: z.now.UnixNano()}
	t.scanner.Scan(z.now, []orca.FileMeta{t.fileMeta})
	return nil
}

func (z *zoneSession) download(t *zoneTurn) (bool, error) {
	c := t.channel
	if c == nil {
		return false, errNoTurn
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	items, e := c.client.List(ctx, "out")
	if e == nil && t.members != nil {
		return z.downloadPCMembers(ctx, t, items)
	}
	if e != nil || len(items) != 1 || items[0].Name != t.fileMeta.Name || items[0].Size != t.fileMeta.Size || items[0].MTimeNS != t.fileMeta.ModifiedNS {
		return false, errNoTurn
	}
	if len(t.scanner.Scan(z.now, []orca.FileMeta{t.fileMeta})) == 0 {
		return false, nil
	}
	raw, e := c.client.GetVerified(ctx, items[0], t.digest)
	if e != nil {
		return false, errNoTurn
	}
	if fresh, e := t.scanner.Record(z.now, t.fileMeta, raw); e != nil || !fresh {
		return false, errNoTurn
	}
	t.output.Data = raw
	z.checkOutput(t)
	return true, nil
}
