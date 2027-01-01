package main

import (
	"context"
	"errors"
	"time"

	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
)

// This private exchange crosses two anonymous pipes only. It is above the
// original PC protocol: all task, file, checksum and region handling still
// runs in localSlot, with the same independent station process on its far end.
type stationAddress struct {
	Comm, Work string
	Allocation uint32
	Slot       int
}

func (r *zoneRoute) address(slot int) stationAddress {
	return stationAddress{r.comm, r.work, r.allocation, slot}
}

type ownedStation struct {
	slot    *localSlot
	uploads map[string]uint64
}

type stationLease struct {
	Address stationAddress
	Seq     uint64
	Region  proto.WorkspaceRegion
	Online  bool
	Uploads map[string]uint64
}

type stationCall struct {
	Preferences                  *station.Settings `json:",omitempty"`
	Address                      stationAddress
	Op, ID                       string
	Region                       proto.WorkspaceRegion
	Background, Interrupt, Claim bool
	ImageBatch                   bool
	DeferGet                     bool
	Task                         string
	Inputs                       []labFile
	Params                       []string
	Budget                       int64
	Resuming, Restarted          bool
	Batch                        uint64
	First                        int
	Folder                       *pcFolderRequest
	Sources                      []string
	Force                        bool
	Recursive                    bool
}

type stationReply struct {
	Status                     proto.PcStatus
	Seq                        uint64
	Region                     proto.WorkspaceRegion
	Failed, Disconnected, Busy bool
	ChecksumFailed             bool
	Jobs                       []station.JobSummary
	Job                        labTask
	Folder                     *pcFolderReply
	Put                        *pcPutReply
	Bound                      int
	Change                     *pcChange
}

// No station channel or connection identifier appears in a saved transcript.
// A key is meaningful only during the lifetime of this single supervisor.
func (p *zoneSupervisor) station(ctx context.Context, c stationCall, begin func() bool) (stationReply, error) {
	a := c.Address
	if a.Comm == "" || a.Work == "" || a.Slot < 1 || a.Slot > 3 || c.DeferGet && (c.Op != "wait" || c.Interrupt) {
		return stationReply{}, errRestore
	}
	owner := p.stations[a]
	if c.Op == "open" {
		if owner != nil {
			return stationReply{}, errRestore
		}
		s, err := (&zoneSession{processes: true, tools: p.tools}).openStation()
		if err != nil {
			return stationReply{Failed: true}, nil
		}
		owner = &ownedStation{slot: s, uploads: map[string]uint64{}}
		p.stations[a] = owner
	}
	if owner == nil {
		return stationReply{}, errRestore
	}
	s := owner.slot
	var out stationReply
	var err error
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	ctx = context.WithValue(ctx, stationResultBudget{}, c.Budget)
	switch c.Op {
	case "open", "status":
	case "preferences":
		if c.Preferences == nil {
			return stationReply{}, errRestore
		}
		err = s.applyPreferences(*c.Preferences)
	case "configure":
		err = s.configure(ctx, c.Region)
	case "close":
		delete(p.stations, a)
		s.close()
		return out, nil
	case "pc-put":
		out.Put, err = s.putPCFiles(ctx, c.ID, c.Inputs, c.Params, c.Force)
	case "pc-mv", "pc-rm":
		out.Change, err = s.managePC(ctx, c)
	case "pc-image-stage":
		if s.pcStageFor(c.ID) != nil {
			out.Bound = 1
		}
	case "pc-plan":
		out.Bound, err = s.pcPlan(c.ID, c.Task, c.Params)
	case "folder":
		if c.Folder == nil {
			return stationReply{}, errRestore
		}
		out.Folder, err = s.readPCFolder(ctx, *c.Folder)
	case "list":
		out.Jobs, err = s.list(ctx)
	case "forget":
		s.forget(c.ID)
	case "wait", "cancel", "collect-image":
		if c.DeferGet {
			ctx = context.WithValue(ctx, deferFixedGet{}, true)
		}
		if c.Interrupt {
			ctx = context.WithValue(ctx, receiveInterrupt{}, true)
		}
		out.Job, err = s.jobAction(ctx, c.Op, c.ID)
	case "run":
		if c.ID == "" || c.Batch == 0 || c.First < 0 || c.First > len(c.Inputs) {
			return stationReply{}, errRestore
		}
		if c.Resuming && !c.Restarted {
			if owner.uploads[c.ID] != c.Batch {
				return stationReply{}, errRestore
			}
		} else if c.Batch != s.seq+1 || c.First != 0 {
			return stationReply{}, errRestore
		}
		attempt := &uploadAttempt{imageBatch: c.ImageBatch, request: c.ID, sources: c.Sources, batch: c.Batch, first: c.First, interrupt: c.Interrupt, resuming: c.Resuming, restarted: c.Restarted}
		if c.Claim {
			attempt.begin = begin
		}
		out.Job, err = s.executeFixed(ctx, c.Background, attempt, c.Task, c.Inputs, c.Params...)
		if u := out.Job.Upload; u != nil && u.Interrupted {
			owner.uploads[c.ID] = c.Batch
		} else {
			delete(owner.uploads, c.ID)
		}
	default:
		return stationReply{}, errRestore
	}
	out.Seq, out.Region, out.Status = s.seq, s.region, s.gateway.LocalStatus()
	out.Failed, out.Disconnected = err != nil, gate.IsLocalDisconnect(err)
	out.Busy = errors.Is(err, gate.ErrLocalBusy)
	out.ChecksumFailed = errors.Is(err, errDownloadChecksum)
	return out, nil
}

// In the child, a proxy never opens its own station or infers a receipt from
// the jobs listing. Even a resumed wait must pass the live owner's checks.
type slotProxy struct {
	pipe    *workspacePipe
	address stationAddress
	last    proto.PcStatus
}

func (w *workspacePipe) open(key stationAddress) (*localSlot, error) {
	s := &localSlot{proxy: &slotProxy{pipe: w, address: key}}
	if _, e := s.remote(stationCall{Op: "open"}, nil); e != nil {
		return nil, e
	}
	return s, nil
}

func (s *localSlot) remote(c stationCall, begin func() bool) (stationReply, error) {
	p := s.proxy
	c.Address = p.address
	reply, err := p.pipe.exchange(workspaceUp{Call: &c})
	if err == nil && reply.Begin && begin != nil {
		reply, err = p.pipe.exchange(workspaceUp{Begun: begin()})
	}
	if err != nil || reply.Answer == nil {
		p.pipe.failed = true
		return stationReply{}, errWorker
	}
	v := *reply.Answer
	s.seq, s.region, p.last = v.Seq, v.Region, v.Status
	if v.Busy {
		return v, gate.ErrLocalBusy
	}
	if v.Disconnected {
		return v, gate.ErrLocalStreamsBroken
	}
	if v.ChecksumFailed {
		return v, errDownloadChecksum
	}
	if v.Failed {
		return v, errSlotJob
	}
	return v, nil
}

func (s *localSlot) lastStatus() proto.PcStatus {
	if s.proxy != nil {
		return s.proxy.last
	}
	return s.gateway.LocalStatus()
}

func (s *localSlot) liveStatus() proto.PcStatus {
	if s.proxy != nil {
		v, _ := s.remote(stationCall{Op: "status"}, nil)
		return v.Status
	}
	return s.gateway.LocalStatus()
}

func (s *localSlot) remoteRun(ctx context.Context, background bool, a *uploadAttempt, kind string, files []labFile, params []string) (labTask, error) {
	if ctx.Err() != nil {
		return labTask{}, ctx.Err()
	}
	if a == nil {
		return labTask{}, errSlotJob
	}
	budget, _ := ctx.Value(stationResultBudget{}).(int64)
	c := stationCall{Op: "run", ID: a.request, Claim: a.begin != nil, Background: background, Task: kind,
		Inputs: files, ImageBatch: a.imageBatch, Sources: a.sources, Params: params, Budget: budget, Interrupt: a.interrupt, Resuming: a.resuming, Restarted: a.restarted, Batch: a.batch, First: a.first}
	v, e := s.remote(c, a.begin)
	return v.Job, e
}

func (s *localSlot) remoteAction(ctx context.Context, action, id string) (labTask, error) {
	if ctx.Err() != nil {
		return labTask{}, ctx.Err()
	}
	budget, _ := ctx.Value(stationResultBudget{}).(int64)
	v, e := s.remote(stationCall{Op: action, ID: id, Budget: budget, Interrupt: ctx.Value(receiveInterrupt{}) == true,
		DeferGet: ctx.Value(deferFixedGet{}) == true}, nil)
	return v.Job, e
}
