package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"

	"wscompute/station"
)

type handoverKey struct{}
type workspacePipe struct {
	in     *bufio.Scanner
	out    *json.Encoder
	boot   *workspaceBoot
	counts workspaceCounts
	failed bool
}

func (w *workspacePipe) receive() (workspaceDown, error) {
	var v workspaceDown
	if !w.in.Scan() {
		if w.in.Err() != nil {
			return v, errWorker
		}
		return v, io.EOF
	}
	if station.DecodeStrict(w.in.Bytes(), &v) != nil {
		return v, errWorker
	}
	return v, nil
}
func (w *workspacePipe) exchange(up workspaceUp) (workspaceDown, error) {
	if w.failed || w.out.Encode(up) != nil {
		return workspaceDown{}, errWorker
	}
	return w.receive()
}

func (w *workspacePipe) Created() bool { return w.boot.Created }
func (w *workspacePipe) Close() error  { return nil }
func (w *workspacePipe) ReadBytes(name string) ([]byte, error) {
	if name != "session.json" {
		return nil, errRestore
	}
	if w.boot.Created {
		return nil, os.ErrNotExist
	}
	return w.boot.State, nil
}
func (w *workspacePipe) Save(name string, value any) error {
	record, ok := value.(savedZones)
	if name != "session.json" || !ok {
		return errRestore
	}
	v, e := w.exchange(workspaceUp{Save: &record})
	if e != nil || !v.Saved {
		w.failed = true
		return errWorker
	}
	return nil
}

// The transcript determines recipients and job ownership. Leases identify
// surviving channels, never recipients. No list, wait, run or file request
// is emitted during replay, including for temporarily disabled routes.
func (w *workspacePipe) reattach(z *zoneSession) error {
	for _, lease := range w.boot.Leases {
		a := lease.Address
		r := z.routes[a.Comm]
		if r == nil || a.Slot < 1 || a.Slot > 3 || r.address(a.Slot) != a || r.slots[a.Slot] != nil {
			return errRestore
		}
		s := &localSlot{proxy: &slotProxy{pipe: w, address: a}, seq: lease.Seq, region: lease.Region}
		r.slots[a.Slot] = s
		if !lease.Online {
			continue
		}
		w.counts.Stations++
		for _, t := range r.turns {
			if t.job != nil && t.stationSlot == a.Slot {
				if t.images != nil {
					w.counts.Jobs += len(t.images.pending)
				} else {
					w.counts.Jobs++
				}
			}
			if u := t.upload; u != nil && u.slot == a.Slot && lease.Uploads[t.id] != 0 {
				u.owner, u.batch = s, lease.Uploads[t.id]
				w.counts.Uploads++
			}
		}
	}
	for _, r := range z.routes {
		for _, t := range r.turns {
			if t.job != nil && r.slots[t.stationSlot] == nil {
				return errRestore
			}
		}
	}
	return nil
}

func workspaceWorker() error {
	for _, file := range []*os.File{os.Stdin, os.Stdout} {
		info, err := file.Stat()
		if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
			return errWorker
		}
	}
	w := &workspacePipe{in: bufio.NewScanner(os.Stdin), out: json.NewEncoder(os.Stdout)}
	w.in.Buffer(make([]byte, 4096), workspaceLineLimit)
	hello, e := w.receive()
	if e != nil || hello.Boot == nil {
		return errWorker
	}
	w.boot = hello.Boot
	ctx := context.WithValue(context.Background(), stationProcesses{}, true)
	z, e := readStoredHost(context.WithValue(ctx, handoverKey{}, w), w, w.boot.Created, w.boot.Empty, false)
	if e != nil {
		return e
	}
	defer func() {
		// The supervisor, not a departing workspace, owns these workers.
		for _, r := range z.routes {
			clear(r.slots)
		}
		z.close()
	}()
	z.supervised, z.store, z.processes = w, w, true
	w.boot.State, w.boot.Leases = nil, nil
	if w.out.Encode(workspaceUp{Ready: &w.counts}) != nil {
		return errWorker
	}
	for {
		q, err := w.receive()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		reply, err := z.storedRequest(ctx, q.Event)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(reply)
		if w.failed || err != nil || w.out.Encode(workspaceUp{Result: raw}) != nil {
			return errWorker
		}
	}
}
