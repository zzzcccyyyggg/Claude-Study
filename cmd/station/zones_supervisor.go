package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"reflect"
	"time"

	"wscompute/station"
	"wscompute/wxbridge"
)

// The only parent/child transport is a pair of private inherited pipes.
// No public input is interpreted as a request to the station supervisor.
const workspaceLineLimit = 12 << 20 // includes a base64-encoded store envelope

type workspaceBoot struct {
	Empty, Created, Warm bool
	State                []byte
	Leases               []stationLease
}
type workspaceDown struct {
	Boot         *workspaceBoot `json:",omitempty"`
	Event        []byte         `json:",omitempty"`
	Answer       *stationReply  `json:",omitempty"`
	Begin, Saved bool
}
type workspaceUp struct {
	Ready  *workspaceCounts
	Result json.RawMessage
	Save   *savedZones
	Call   *stationCall
	Begun  bool
}
type workspaceCounts struct{ Stations, Jobs, Uploads int }

type zoneSupervisor struct {
	store     *wxbridge.Store
	empty     bool
	child     *lineWorker
	scratch   string
	stations  map[stationAddress]*ownedStation
	committed [32]byte
}

// Only this child's ephemeral files are placed here. A killed workspace
// cannot run its defers, and its file worker may still be draining EOF.
func (p *zoneSupervisor) stopWorkspace() error {
	p.child.close()
	if p.scratch == "" {
		return nil
	}
	until := time.Now().Add(3 * time.Second)
	for {
		err := os.RemoveAll(p.scratch)
		if err == nil {
			p.scratch = ""
			return nil
		}
		if time.Now().After(until) {
			return err
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func (p *zoneSupervisor) close() {
	_ = p.stopWorkspace()
	for _, owner := range p.stations {
		owner.slot.close()
	}
	clear(p.stations)
	_ = p.store.Close()
}

// Check the actual on-disk document on each handover. A different valid
// snapshot, even one from an older event in this store, cannot inherit the
// live station handles. The parent holds the store's writer lock throughout.
func (p *zoneSupervisor) start(ctx context.Context) (workspaceCounts, error) {
	warm := p.child != nil
	if err := p.stopWorkspace(); err != nil {
		return workspaceCounts{}, err
	}
	boot := workspaceBoot{Empty: p.empty, Created: !warm && p.store.Created(), Warm: warm}
	if !boot.Created {
		raw, err := p.store.ReadBytes("session.json")
		if err != nil || len(raw) > 6<<20 {
			return workspaceCounts{}, errRestore
		}
		sum := sha256.Sum256(raw)
		if warm && p.committed != sum {
			return workspaceCounts{}, errRestore
		}
		p.committed = sum
		boot.State = raw
	}
	for addr, owner := range p.stations {
		s := owner.slot
		boot.Leases = append(boot.Leases, stationLease{Address: addr, Seq: s.seq, Region: s.region, Online: !s.disconnected(), Uploads: owner.uploads})
	}
	exe, e := os.Executable()
	if e != nil {
		return workspaceCounts{}, e
	}
	p.scratch, e = os.MkdirTemp("", "zones-workspace-")
	if e != nil {
		return workspaceCounts{}, e
	}
	cmd := exec.Command(exe, "-offline-workspace-worker")
	cmd.Env = append(workerEnvironment(), "TEMP="+p.scratch, "TMP="+p.scratch, "TMPDIR="+p.scratch)
	p.child, e = startLines(cmd, workspaceLineLimit)
	if e != nil {
		return workspaceCounts{}, e
	}
	up, err := p.talk(ctx, workspaceDown{Boot: &boot})
	if err != nil {
		return workspaceCounts{}, err
	}
	if up.Ready == nil {
		return workspaceCounts{}, errRestore
	}
	return *up.Ready, nil
}

// An event is serialized including any write-ahead fence, uploads, the
// queue claim immediately before run, and the durable result. Never retry
// a partial conversation after loss of a pipe.
func (p *zoneSupervisor) talk(ctx context.Context, next workspaceDown) (workspaceUp, error) {
	ctx, stop := context.WithTimeout(ctx, 3*time.Minute)
	defer stop()
	for {
		var v workspaceUp
		if e := p.child.call(ctx, next, &v); e != nil {
			return workspaceUp{}, e
		}
		switch {
		case v.Save != nil:
			if v.Save.Version != 2 || v.Save.Checksum != v.Save.checksum() {
				return workspaceUp{}, errRestore
			}
			b, e := json.Marshal(v.Save)
			if e != nil || len(b) > 6<<20 {
				return workspaceUp{}, errRestore
			}
			if e = p.store.Save("session.json", v.Save); e != nil {
				return workspaceUp{}, e
			}
			p.committed = sha256.Sum256(b)
			next = workspaceDown{Saved: true}
		case v.Call != nil:
			result, e := p.station(ctx, *v.Call, func() bool {
				var ack workspaceUp
				return p.child.call(ctx, workspaceDown{Begin: true}, &ack) == nil && ack.Begun
			})
			if e != nil {
				return workspaceUp{}, e
			}
			next = workspaceDown{Answer: &result}
		default:
			return v, nil
		}
	}
}

func (p *zoneSupervisor) input(ctx context.Context, raw []byte) (json.RawMessage, error) {
	var q zoneInput
	if station.DecodeStrict(raw, &q) == nil && reflect.DeepEqual(q, zoneInput{Op: "restart-workspace"}) {
		stats, e := p.start(ctx)
		if e != nil {
			return nil, e
		}
		return json.Marshal(row{"action": "restarted", "stations": stats.Stations, "jobs": stats.Jobs, "uploads": stats.Uploads})
	}
	// No event has been sent yet. If the previous child exited between
	// complete requests, attach a replacement before accepting this one.
	// A pipe loss during talk itself must never retry the input.
	if !p.child.connected() {
		if _, e := p.start(ctx); e != nil {
			return nil, e
		}
	}
	up, e := p.talk(ctx, workspaceDown{Event: raw})
	if e != nil {
		return nil, e
	}
	if len(up.Result) == 0 {
		return nil, errWorker
	}
	return up.Result, nil
}

func runSupervised(ctx context.Context, r io.Reader, w io.Writer, dir string, empty bool) error {
	store, err := wxbridge.OpenStore(dir)
	if err != nil {
		return err
	}
	p := zoneSupervisor{store: store, empty: empty, stations: map[stationAddress]*ownedStation{}}
	defer p.close()
	if _, err = p.start(ctx); err != nil {
		return err
	}
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 4096), historyLimit)
	out := json.NewEncoder(w)
	for scan.Scan() {
		got, err := p.input(ctx, scan.Bytes())
		if err != nil {
			return err
		}
		if err = out.Encode(got); err != nil {
			return err
		}
	}
	return scan.Err()
}
