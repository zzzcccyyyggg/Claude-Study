package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"wscompute/station"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

// Only the explicit store modes persist a transcript.
// The write before execution is a fence for interrupted fixed jobs: the
// next process reports an uncertain result instead of submitting it again.
type savedZones struct {
	Incoming *interruptedInput `json:"incoming,omitempty"`
	Version  int               `json:"version"`
	Snapshot []byte            `json:"snapshot"`
	Pending  string            `json:"pending,omitempty"`
	Checksum [32]byte          `json:"checksum"`
}

// Bind the execution fence to the exact transcript. The inner checkpoint
// alone cannot detect a lost or damaged pending ID. This is a corruption
// check, not authentication of records supplied by somebody else.
func (p *savedZones) checksum() [32]byte {
	h := sha256.New()
	io.WriteString(h, "offline-zones-store-v2\x00")
	io.WriteString(h, p.Pending)
	h.Write([]byte{0})
	if p.Incoming != nil {
		raw, _ := json.Marshal(p.Incoming)
		io.WriteString(h, "incoming\x00")
		h.Write(raw)
		h.Write([]byte{0})
	}
	h.Write(p.Snapshot)
	return [32]byte(h.Sum(nil))
}

// The supervisor can keep the writer lock while replacing its workspace child.
type zoneStorage interface {
	Created() bool
	ReadBytes(string) ([]byte, error)
	Save(string, any) error
	Close() error
}

func (s *zoneSession) save(store zoneStorage, id string) error {
	if !s.roomForRecovery(id) {
		return errHistoryCapacity
	}
	snap, e := s.history.checkpoint()
	if e != nil {
		return e
	}
	record := savedZones{Version: 2, Snapshot: snap["snapshot"].([]byte), Pending: id}
	record.Checksum = record.checksum()
	return store.Save("session.json", record)
}
func (z *zoneSession) interrupted(id string) (row, error) {
	t := z.turns[id]
	if !z.authorized(t) {
		return nil, errRestore
	}
	progress, ok := z.queue.Progress(id)
	if !ok || !z.queue.Ready(id) && !(t.canCompute && progress.Phase == "sent") {
		return nil, errRestore
	}
	if e := z.queue.Complete(id, "上一次任务在保存结果前中断，执行结果未知。请核对后再提交。"); e != nil {
		return nil, e
	}
	z.completed(t, false)
	t.inputs = nil
	t.upload = nil
	t.canCompute = false
	t.closeTransfer()
	t.output = nil
	z.wechat.SetBusy(t.thread, z.hasReady(t.thread))
	return row{"action": "interrupted", "id": id}, nil
}

func loadStored(ctx context.Context, s *wxbridge.Store, newDir bool) (*zoneSession, error) {
	return loadStoredHost(ctx, s, newDir, false)
}

func loadStoredHost(ctx context.Context, s *wxbridge.Store, newDir, empty bool) (*zoneSession, error) {
	return readStoredHost(ctx, s, newDir, empty, false)
}

func loadStoredForExport(ctx context.Context, s *wxbridge.Store) (*zoneSession, error) {
	return readStoredHost(ctx, s, false, false, true)
}

func readStoredHost(ctx context.Context, s zoneStorage, newDir, empty, export bool) (*zoneSession, error) {
	var prev savedZones
	raw, err := s.ReadBytes("session.json")
	if errors.Is(err, os.ErrNotExist) && newDir && s.Created() {
		var z *zoneSession
		if empty {
			z = newZoneHost(workspace.New())
		} else {
			z, err = newZones()
			if err != nil {
				return nil, err
			}
		}
		z.now = z.now.UTC()
		z.history = &zoneHistory{Version: 1, QueueClock: true, Epoch: z.now, Empty: empty}
		if e := z.save(s, ""); e != nil {
			z.close()
			return nil, e
		}
		return z, nil
	}
	if err != nil || len(raw) > storedWireLimit || station.DecodeStrict(raw, &prev) != nil || prev.Version != 2 || prev.Incoming != nil && prev.Pending != "" || prev.Checksum != prev.checksum() {
		return nil, errRestore
	}
	// Only accept the writer's exact envelope. Unknown, duplicate or
	// case-aliased fields must not silently alter replay decisions.
	canonical, err := json.Marshal(prev)
	if err != nil || !bytes.Equal(raw, canonical) {
		return nil, errRestore
	}
	z, err := restoreZones(ctx, prev.Snapshot)
	if err != nil {
		return nil, err
	}
	// Check the initial host, even if all of its original allocations
	// have since been retired. An interrupted job must remain untouched
	// when a directory is opened with the wrong mode.
	if !export && z.history.Empty != empty {
		z.close()
		return nil, errRestore
	}
	if prev.Incoming != nil {
		if err = z.restoreInput(prev.Incoming); err != nil {
			z.close()
			return nil, errRestore
		}
	}
	if prev.Pending != "" {
		out, e := z.interrupted(prev.Pending)
		if e != nil {
			z.close()
			return nil, errRestore
		}
		z.history.append(zoneRecord{Dispatch: true, Revision: zoneRevision, Request: zoneInput{Op: "interrupted", ID: prev.Pending}, Result: rowHash(out)})
	}
	// Resolve the fixed job fence first. A request that reached compute
	// already has a delivery receipt and must not produce a second warning.
	recovery, err := z.recoverUncertain(ctx)
	if err != nil {
		z.close()
		return nil, err
	}
	if recovery != nil {
		z.history.append(zoneRecord{Dispatch: true, Revision: zoneRevision, Request: zoneInput{Op: "auto-recover"}, Result: rowHash(recovery)})
	}
	before := len(z.history.Events)
	if err := z.recoverStaged(ctx); err != nil {
		z.close()
		return nil, err
	}
	if !export && (prev.Incoming != nil || prev.Pending != "" || recovery != nil || z.jobsLost || len(z.history.Events) != before) {
		if err = z.save(s, ""); err != nil {
			z.close()
			return nil, err
		}
	}
	return z, nil
}

func runStored(ctx context.Context, r io.Reader, w io.Writer, dir string) error {
	return runStoredHost(ctx, r, w, dir, false, stationToolset{})
}

func runStoredHost(ctx context.Context, r io.Reader, w io.Writer, dir string, empty bool, tools stationToolset) error {
	return runStoredHomes(ctx, r, w, dir, empty, tools, homeOptions{})
}

func runStoredHomes(ctx context.Context, r io.Reader, w io.Writer, dir string, empty bool, tools stationToolset, homes homeOptions) error {
	s, e := wxbridge.OpenStore(dir)
	if e != nil {
		return e
	}
	defer s.Close()
	z, e := loadStoredHost(ctx, s, s.Created(), empty)
	if e != nil {
		return e
	}
	defer z.close()
	z.processes = ctx.Value(stationProcesses{}) == true
	z.tools = tools
	z.store = s
	if err := z.attachHomes(homes); err != nil {
		return err
	}
	in := bufio.NewScanner(r)
	in.Buffer(make([]byte, 4096), outputEventLimit)
	out := json.NewEncoder(w)
	for in.Scan() {
		reply, err := z.storedRequest(ctx, in.Bytes())
		if err != nil {
			return err
		}
		if e = out.Encode(reply); e != nil {
			return e
		}
	}
	return in.Err()
}

func (z *zoneSession) storedRequest(ctx context.Context, raw []byte) (row, error) {
	var e error
	var q zoneInput
	var reply row
	switch {
	case station.DecodeStrict(raw, &q) != nil || !q.fitsLine(len(raw), historyLimit) || q.Op == "resume" || q.Op == "checkpoint":
		reply = row{"action": "error", "error": "此输入不能写入持久会话"}
	default:
		reply, e = z.persistEvent(ctx, q)
		if e == nil {
			z.projectHomeQuery(q, reply)
		}
		if e != nil {
			if z.fenced {
				return nil, e
			}
			reply = row{"action": "error", "error": e.Error()}
		}
	}
	return reply, nil
}

// persistEvent is shared by the streaming CLI and the stored panel. Once
// a commit fails, do not accept another operation against uncommitted state.
func (z *zoneSession) persistEvent(ctx context.Context, q zoneInput) (row, error) {
	if z.store == nil {
		return z.event(ctx, q)
	}
	if z.fenced {
		return nil, errRestore
	}
	before := len(z.history.Events)
	reply, e := z.event(ctx, q)
	if e != nil {
		return nil, e
	}
	if z.fenced || z.history.full || len(z.history.Events) != before {
		if e = z.save(z.store, ""); e != nil {
			z.fenced = true
			return nil, e
		}
		z.fenced = false
		if !z.publishHeartbeats() {
			reply["heartbeat_error"] = "WRITE_FAILED"
		}
	}
	return reply, nil
}
