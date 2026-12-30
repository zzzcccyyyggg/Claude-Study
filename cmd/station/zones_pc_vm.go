package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path"
	"strings"
	"time"

	"wscompute/station"
	"wscompute/wxbridge"
)

func parsePCVM(c pcCommand, args []string) (pcCommand, error) {
	bad := func() (pcCommand, error) { return pcCommand{}, errNoTurn }
	if len(args) == 1 && args[0] == "stop" {
		c.Op = "pc-vm-stop"
		return c, nil
	}
	if len(args) < 2 || args[0] != "放" && args[0] != "取" {
		return bad()
	}
	flags := true
	var rest []string
	for _, a := range args[1:] {
		switch {
		case flags && a == "--":
			flags = false
		case flags && a == "--yes":
			c.Yes = true
		case flags && strings.HasPrefix(a, "-") && a != "-":
			return bad()
		default:
			rest = append(rest, a)
		}
	}
	put := args[0] == "放"
	if put && len(rest) != 2 || !put && len(rest) != 1 {
		return bad()
	}
	c.Op = "pc-vm-get"
	i := len(rest) - 1
	if put {
		src := rest[0]
		if clean, err := station.CleanRel(src); err != nil || clean != src || !station.ValidSharedPath(src) {
			return bad()
		}
		if strings.HasSuffix(rest[i], "/") {
			rest[i] += path.Base(src)
		}
		c.Op = "pc-vm-put"
	}
	guest, err := vmCopyPath(rest[i], put)
	if err != nil && !put {
		// Only the exact receipt of a previously committed backup can be
		// used below. Other VM routes retain the blanket .pc restriction.
		candidate := rest[i]
		if !strings.HasPrefix(candidate, "/") {
			candidate = "/home/dev/" + candidate
		}
		if _, ok := station.GuestFilePath(candidate, false); ok && strings.HasPrefix(candidate, pcBackupPrefix) {
			guest, err = candidate, nil
		}
	}
	if err != nil || !wxbridge.VisibleOutputName(path.Base(guest)) || put && !strings.EqualFold(path.Ext(guest), path.Ext(rest[0])) {
		return bad()
	}
	rest[i] = guest
	c.Params = rest
	return c, nil
}

// A guest name is scoped to the live allocation and originating request.
// Only the worker sees the private directory. Preserve the leaf for the
// station's normal collision handling when it saves a result.
type pcVMFile struct {
	private string
	meta    pcStagedFile
}

// File and directory aliases must have the same meaning on Windows and Linux.
func (st *pcStage) canAddGuest(name string) bool {
	a := strings.Split(name, "/")
	for existing := range st.guests {
		b := strings.Split(existing, "/")
		for i := 0; i < min(len(a), len(b)); i++ {
			if !strings.EqualFold(a[i], b[i]) {
				break
			}
			if a[i] != b[i] || i+1 == min(len(a), len(b)) {
				return false
			}
		}
	}
	return true
}

func (z *zoneSession) canStopGuest(t *zoneTurn, s *localSlot) bool {
	for _, other := range z.turns {
		if other == t {
			continue
		}
		if other.guest != nil && other.guest.owner == s {
			return false
		}
		if st := s.pcStageFor(other.id); st != nil && len(st.guests) > 0 && other.canCompute && other.stationAnswer == "" {
			return false
		}
	}
	return true
}

func (z *zoneSession) pcGuestOwner(ctx context.Context, q zoneInput) (*zoneTurn, int, error) {
	if !z.vmEnabled || z.replaying || z.history != nil || z.store != nil || ctx.Err() != nil {
		return nil, 0, errNoTurn
	}
	// A text-only port owner may stop its own guest without obtaining
	// access to the station's folder. All copy operations still require
	// their original grants, including when a turn also opened ports.
	if q.Op == "pc-vm-stop" {
		if t := z.pcPortTurn(ctx, q.ID); t != nil && len(t.inputs) == 0 {
			slot, e := z.manager.RouteVMFiles(z.comm, t.work, q.Slot)
			if s := z.slots[slot.Slot]; e == nil && s != nil && s.portTurn == t.id && s.gateway.LocalStatus().StreamConnected {
				return t, slot.Slot, nil
			}
		}
	}
	t, n, err := z.pcFolderOwner(q)
	if err != nil {
		return nil, 0, errNoTurn
	}
	// Reading an existing receipt must not depend on being able to start
	// another job. Ownership and both current permissions still apply.
	if q.Op != "pc-tool-wait" && q.Op != "pc-exec-cancel" && (!t.canCompute || t.job != nil || t.stationJobID != "" || t.stationAnswer != "" || t.output != nil || t.decision != nil) {
		return nil, 0, errNoTurn
	}
	slot, err := z.manager.RouteVMFiles(z.comm, t.work, q.Slot)
	if err != nil || slot.Slot != n {
		return nil, 0, errNoTurn
	}
	return t, n, nil
}

func (z *zoneSession) pcVM(ctx context.Context, q zoneInput) (row, error) {
	t, n, err := z.pcGuestOwner(ctx, q)
	if err != nil {
		return nil, err
	}
	s := z.slots[n]
	if s == nil || !s.vmEnabled || s.proxy != nil || !vmFilesAllowed(s.gateway.LocalStatus()) {
		return nil, errNoTurn
	}
	st := s.pcStageFor(t.id)
	canStop := q.Op == "pc-vm-stop" && (s.hasPCReceipt(t.id) || s.portTurn == t.id && s.gateway.LocalStatus().StreamConnected)
	if (st == nil && !canStop) || (st != nil && st.job != "") {
		return nil, errNoTurn
	}
	run, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	defer func() {
		status := s.gateway.LocalStatus()
		z.captureStation(t.work, n, &status)
	}()
	switch q.Op {
	case "pc-get":
		return z.collectVMResult(run, t, n, s, st, q)
	case "pc-vm-stop":
		if (!canStop && len(st.guests) == 0) || !z.canStopGuest(t, s) {
			return nil, errNoTurn
		}
		task, err := s.vmFiles(run, "stop", "", nil)
		if err != nil {
			return nil, errNoTurn
		}
		out := pcReply(q.Op, t.work, n, 0, "Linux 虚拟机已关机")
		out["id"], out["state"], out["requests"] = t.id, task.State, task.Trace
		return out, nil
	case "pc-vm-put", "pc-vm-get":
		return s.copyPCVM(run, t.work, n, st, q)
	}
	return nil, errNoTurn
}

func (s *localSlot) copyPCVM(ctx context.Context, work string, n int, st *pcStage, q zoneInput) (row, error) {
	put := q.Op == "pc-vm-put"
	if put && len(q.Params) != 2 || !put && len(q.Params) != 1 {
		return nil, errNoTurn
	}
	logical := q.Params[len(q.Params)-1]
	f, found := st.guests[logical]
	if !put && strings.HasPrefix(logical, pcBackupPrefix) {
		for _, batch := range st.backups {
			if f, found = batch[logical]; found {
				break
			}
		}
	}
	var id [16]byte
	rand.Read(id[:])
	req := station.VMFileRequest{ID: hex.EncodeToString(id[:]), Yes: q.Mode == "yes"}
	kind := "vm.files.get"
	project := st.project
	if put {
		src, meta, ok := st.source(q.Params[0])
		req.Path = src
		if !ok || !found && len(st.guests) >= 5 {
			return nil, errNoTurn
		}
		if !found {
			if !st.canAddGuest(logical) {
				return nil, errNoTurn
			}
			if rel, ok := strings.CutPrefix(logical, pcSyncDir+"/"); ok {
				if project == "" {
					project = rand.Text()
				}
				f.private = syncGuestPath(project, rel)
			} else {
				f.private = "/home/dev/" + rand.Text() + "/" + path.Base(logical)
			}
		}
		f.meta = meta
		kind = "vm.files.put"
	} else if !found || len(st.results) >= 5 {
		return nil, errNoTurn
	}
	req.Guest = f.private
	var task labTask
	if _, err := s.ensureCopyGuest(ctx, &task); err != nil {
		return nil, errNoTurn
	}
	var receipt vmCopyReceipt
	if err := s.requestVMCopy(ctx, &task, kind, req, &receipt); err != nil || ctx.Err() != nil ||
		receipt.Bytes == nil || *receipt.Bytes != f.meta.size {
		return nil, errNoTurn
	}
	if status := s.gateway.LocalStatus(); !vmFilesAllowed(status) || status.VMState != "running" {
		return nil, errNoTurn
	}
	label, dest := "已放到 ", logical
	size := pcSize(float64(f.meta.size))
	if put {
		if receipt.Path != req.Guest || receipt.Renamed {
			return nil, errNoTurn
		}
		if st.guests == nil {
			st.guests = make(map[string]pcVMFile)
		}
		st.guests[logical] = f
		st.project = project
	} else {
		if !vmResultMatches(req.Guest, receipt) {
			return nil, errNoTurn
		}
		if st.results == nil {
			st.results = make(map[string]pcStagedFile)
		}
		if _, exists := st.results[receipt.Path]; exists {
			return nil, errNoTurn
		}
		st.results[receipt.Path] = f.meta
		label, dest = "已保存到 ", receipt.Path
		if receipt.Renamed {
			size += "（已使用新的安全文件名）"
		}
	}
	out := pcReply(q.Op, work, n, 0, label+pcVisible(dest)+"\n"+size)
	out["id"], out["path"], out["bytes"], out["requests"] = q.ID, dest, f.meta.size, task.Trace
	if !put {
		out["renamed"] = receipt.Renamed
	}
	return out, nil
}

// vm 取 ends at the station. Only a separate get may produce a workspace
// attachment, and it must still match the original inbound receipt.
func (z *zoneSession) collectVMResult(ctx context.Context, t *zoneTurn, n int, s *localSlot, st *pcStage, q zoneInput) (row, error) {
	if len(q.Params) != 2 || !validPCNames(q.Params[0], q.Params[1]) {
		return nil, errNoTurn
	}
	src, dest := q.Params[0], q.Params[1]
	meta, ok := st.results[src]
	if !ok {
		return nil, errNoTurn
	}
	task := labTask{ID: "vm-" + rand.Text()}
	defer s.clearReceiver(task.ID)
	data, err := s.fetchOutput(ctx, &task, station.OutputFile{Path: src, Bytes: meta.size}, true)
	if err != nil || ctx.Err() != nil || int64(len(data)) != meta.size || digestFile(data) != meta.digest ||
		!vmFilesAllowed(s.gateway.LocalStatus()) || restrictedAttachment(dest, data) ||
		!wxbridge.EligibleOutput(wxbridge.Attachment{Name: dest, Data: data}) {
		return nil, errNoTurn
	}
	if z.publish(t, &labFile{Name: dest, Data: data}) != nil {
		return nil, errNoTurn
	}
	text := fmt.Sprintf("已取到 %s（%s）", pcVisible(pcOutDir+dest), pcSize(float64(len(data))))
	out := pcReply(q.Op, t.work, n, 0, text)
	out["path"], out["sha256"] = src, t.digest
	out["id"], out["name"], out["size"], out["requests"] = t.id, dest, len(data), task.Trace
	return z.finishStationTurn(t, true, out, "已从虚拟机取回附件，文件校验通过。")
}
