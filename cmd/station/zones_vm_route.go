package main

import (
	"context"
	"crypto/rand"
	"errors"
	"reflect"
	"time"

	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
)

// Only the non-persistent VM launcher sets this value. Neither a stored
// transcript nor a message can opt a running host into native operations.
type zoneVMFiles struct{}

func (s *localSlot) enableVMFiles() {
	s.vmEnabled = true
	s.gateway.State.Caps = append(s.gateway.State.Caps, "vm-files")
	s.gateway.State.Policy = gate.PolicyFile{Server: []string{"task", "native"}, Set: []string{"task", "native"}}
}

// Keep the address private and bind it to this allocation of the slot.
// The guest path, name and content cannot be supplied by a get request.
type vmDeposit struct {
	owner        *localSlot
	slot         int
	path, digest string
}

func (z *zoneSession) vmFileEvent(ctx context.Context, q zoneInput) (row, error) {
	if !z.vmEnabled || z.replaying || z.history != nil || z.store != nil ||
		!reflect.DeepEqual(q, zoneInput{Op: "vm-files", ID: q.ID, Mode: q.Mode, Slot: q.Slot}) ||
		q.Mode != "put" && q.Mode != "get" && q.Mode != "stop" {
		return nil, errNoTurn
	}
	t := z.turns[q.ID]
	if !z.authorized(t) || t.job != nil || t.upload != nil || len(t.inputs) != 1 || t.output != nil ||
		z.manager.AuthorizeFiles(z.comm, t.work) != nil || (t.guest == nil) != (q.Mode == "put") {
		return nil, errNoTurn
	}
	viaBackend := !z.queue.Ready(t.id)
	if viaBackend {
		p, ok := z.queue.Progress(t.id)
		if !ok || p.Phase != "sent" || !t.canCompute {
			return nil, errNoTurn
		}
	}
	slot, e := z.manager.RouteVMFiles(z.comm, t.work, q.Slot)
	if e != nil {
		return nil, e
	}
	n := slot.Slot
	if t.guest != nil {
		if t.guest.slot != n {
			return nil, errNoTurn
		}
		if t.guest.owner != z.slots[n] || t.guest.owner.disconnected() {
			if e = z.lostStationJob(t); e != nil {
				return nil, e
			}
			return row{"action": "failed", "id": q.ID, "slot": n}, nil
		}
	}
	if q.Mode == "stop" {
		for _, other := range z.turns {
			if other != t && other.guest != nil && other.guest.owner == t.guest.owner {
				return nil, errNoTurn
			}
		}
	}
	file := t.inputs[0]
	if !station.ValidSharedName(file.Name) || len(file.Data) > gate.LocalAttachmentLimit {
		return nil, errJobArgs
	}
	locale, e := z.manager.LocaleStatus(t.work)
	if e != nil {
		return nil, e
	}
	region := proto.WorkspaceRegion{Timezone: locale.Identity.Timezone, Locale: locale.Identity.Locale}
	run, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	s, e := z.prepareStation(run, n, region)
	if e != nil {
		return nil, e
	}
	if !s.vmEnabled || t.guest != nil && t.guest.owner != s {
		return nil, errNoTurn
	}
	defer func() {
		status := s.gateway.LocalStatus()
		z.captureStation(t.work, n, &status)
	}()
	out := row{"id": q.ID, "work": t.work, "slot": n, "region": region}
	if q.Mode == "stop" {
		job, e := s.vmFiles(run, "stop", "", nil)
		if e != nil {
			return nil, e
		}
		out["action"], out["requests"], out["state"] = "vm-stopped", job.Trace, job.State
		return out, nil
	}

	ready, e := s.vmFiles(run, "ensure", "", nil)
	if e != nil {
		return nil, e
	}
	address := t.guest
	var body []byte
	if q.Mode == "put" {
		address = &vmDeposit{s, n, "/home/dev/" + rand.Text() + ".bin", digestFile(file.Data)}
		body = file.Data
	}
	job, e := s.vmFiles(run, q.Mode, address.path, body)
	if e != nil {
		return nil, e
	}
	out["requests"] = append(ready.Trace, job.Trace...)
	out["bytes"], out["sha256"] = len(file.Data), address.digest
	if q.Mode == "put" {
		t.guest = address
		out["action"] = "vm-stored"
		return out, nil
	}
	if job.File == nil || len(job.File.Data) != len(file.Data) || digestFile(job.File.Data) != address.digest {
		return nil, errors.New("客机取回的文件与当前会话上传记录不一致")
	}
	if !viaBackend && !z.queue.Begin(t.id) {
		return nil, errNoTurn
	}
	t.guest = nil
	out["action"] = "completed"
	text := "已从虚拟机取回附件，文件校验通过。"
	if z.publish(t, &labFile{Name: file.Name, Data: job.File.Data}) != nil {
		text = "文件未能发布到当前会话。"
		out["action"] = "failed"
	}
	return z.finishStationTurn(t, viaBackend, out, text)
}
