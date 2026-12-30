package main

import (
	"context"
	"fmt"
	"path"
	"reflect"
	"slices"

	"wscompute/station"
	"wscompute/wxbridge"
)

// Only assistant-pc can create these normalized observations. They share
// the existing history envelope. An unmarked wait still collects inline.
const deferredMode = "defer-get"

func fixedFileTask(name string) bool {
	return nativeFixedOutput[name] != "" || isPCImageTask(name) || name == "响度统一"
}

func canDeferStation(t *zoneTurn) bool {
	return t != nil && t.managed() && !t.manualBackend && t.job != nil && t.job.viaBackend &&
		t.images == nil && t.member == "" && t.guest == nil && t.upload == nil && t.output == nil &&
		t.deferred == nil && t.decision == nil && t.stationAnswer == "" && t.stationTask == t.job.task && fixedFileTask(t.stationTask)
}

func validDeferredWait(j labTask, failed bool) bool {
	if !fixedFileTask(j.Task) || !validSlotJob(j.ID, j.Task, j.State) || j.Status == nil || j.Region == nil ||
		j.Table != nil && (failed || !j.tableFailure() && !j.Table.TransferLimited || !j.tableOutput(nil, false)) ||
		!reflect.DeepEqual(j, labTask{ID: j.ID, Task: j.Task, State: j.State, Trace: j.Trace, Status: j.Status, Region: j.Region, Text: j.Text, Deferred: j.Deferred, WaitInfo: j.WaitInfo, Table: j.Table}) ||
		slices.ContainsFunc(j.Trace, func(op string) bool { return op != "wait" }) {
		return false
	}
	if failed || j.State != "done" {
		return (j.State == "failed" || j.State == "cancelled" && !failed) && j.Deferred == nil && j.WaitInfo == nil && j.Text == ""
	}
	if j.Table != nil && j.Table.TransferLimited {
		return true // validated terminal details, no pending download
	}
	return j.WaitInfo.validStates(j) && j.WaitInfo.valid(j) && j.Deferred != nil && j.Text == j.Deferred.Path && validDeferredOutput(j.ID, j.Task, *j.Deferred)
}

func (rec zoneRecord) validDeferred() bool {
	q, o := rec.Request, rec.Outcome
	if rec.Revision < 17 || o == nil || o.Members != nil || o.ImageStates != nil || q.Mode != deferredMode || q.ID == "" {
		return false
	}
	j := o.Job
	if j.WaitInfo != nil && j.WaitInfo.Counts != nil && rec.Revision < 18 {
		return false
	}
	switch q.Op {
	case "wait":
		return reflect.DeepEqual(q, zoneInput{Op: q.Op, Mode: deferredMode, ID: j.ID}) && validDeferredWait(j, o.Failed)
	case "pc-get":
		if o.Failed || !reflect.DeepEqual(q, zoneInput{Op: q.Op, Mode: deferredMode, ID: q.ID, Slot: q.Slot, Params: q.Params}) ||
			len(q.Params) != 2 || !validPCNames(q.Params[0], q.Params[1]) || !flatPCResult(q.Params[0]) ||
			j.File == nil || j.File.Name != path.Base(q.Params[0]) ||
			!reflect.DeepEqual(j, labTask{ID: j.ID, Task: j.Task, State: "done", Trace: j.Trace, File: j.File, ReceiverProcess: j.ReceiverProcess}) {
			return false
		}
		return validDeferredOutput(j.ID, j.Task, station.OutputFile{Path: q.Params[0], Bytes: int64(len(j.File.Data))}) &&
			validDownloadTrace(j) && wxbridge.EligibleRecordedOutput(wxbridge.Attachment{Name: q.Params[1], Data: j.File.Data}, false)
	}
	return false
}

// Read exactly the path observed by wait. Neither a new slot with the same
// number nor an imported workspace can recreate the worker's folder grant.
// On replay only the bytes in the accepted get record can populate out/.
func (z *zoneSession) getDeferred(ctx context.Context, q zoneInput) (row, error) {
	t, n, e := z.pcFolderOwner(q)
	if e != nil || t.deferred == nil || t.stationSlot != n || t.job != nil || t.member != "" || t.canCompute ||
		t.images != nil || t.output != nil || t.decision != nil || t.stationAnswer != "" ||
		!validDeferredOutput(t.stationJobID, t.stationTask, *t.deferred) || len(q.Params) != 2 ||
		t.deferred.Path != q.Params[0] || !validPCNames(q.Params[0], q.Params[1]) || ctx.Err() != nil {
		return nil, errNoTurn
	}
	var o *recordedJob
	if z.replaying {
		o, z.outcome = z.outcome, nil
	} else {
		s := z.slots[n]
		if s == nil || s.disconnected() {
			return nil, errNoTurn
		}
		v, err := s.readPCFolder(ctx, pcFolderRequest{"pc-get-fixed", t.stationJobID, t.id, t.deferred.Path})
		if err != nil || v == nil || v.Member == nil {
			return nil, errNoTurn
		}
		o = &recordedJob{Job: *v.Member}
	}
	rec := zoneRecord{Request: q, Revision: zoneRevision, Outcome: o}
	if !rec.validDeferred() || o.Job.ID != t.stationJobID || o.Job.Task != t.stationTask || sensitiveRecord(rec) || ctx.Err() != nil {
		return nil, errNoTurn
	}
	f := labFile{Name: q.Params[1], Data: o.Job.File.Data}
	size := int64(len(f.Data))
	if t.deferred.Bytes >= 0 && size != t.deferred.Bytes || t.deferred.Bytes < 0 && size > station.InlineBytes ||
		!z.pcMemberSpace(t, []*labFile{&f}) || z.publish(t, &f) != nil {
		return nil, errNoTurn
	}
	if !z.replaying && z.history != nil {
		z.outcome = o
	}
	if o.Job.File.Name != f.Name {
		t.stationSource = o.Job.File.Name
	}
	t.deferred = nil
	t.stationAnswer = fmt.Sprintf("%s已完成，生成 %d 字节的文件。", t.stationTask, size)
	out := pcReply(q.Op, t.work, n, 0, fmt.Sprintf("已取到 %s（%s）", pcVisible(pcOutDir+f.Name), pcSize(float64(size))))
	out["id"], out["job"], out["task"] = t.id, t.stationJobID, t.stationTask
	out["path"], out["name"], out["size"], out["sha256"] = q.Params[0], f.Name, len(f.Data), t.digest
	out["requests"], out["result"] = o.Job.Trace, t.stationAnswer
	return out, nil
}
