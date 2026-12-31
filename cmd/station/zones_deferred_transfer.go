package main

import (
	"encoding/json"
	"reflect"
	"slices"
	"time"

	"wscompute/gate"
	"wscompute/proto"
	"wscompute/workspace"
)

// Only accept a gateway measurement for the file that actually crossed
// the station boundary. Keep its clock separate from the simulated loop.
func validPCTransfer(x *proto.XferStat, kind string, size int64) bool {
	if x == nil || kind != "put" && kind != "get" || x.Kind != kind || size <= 0 ||
		size > gate.LocalAttachmentLimit || x.Bytes != size || x.Ms < 1 || x.Ms >= 1<<53 {
		return false
	}
	at, err := time.Parse(time.RFC3339, x.At)
	return err == nil && at.Year() > 0 && x.At == at.UTC().Format(time.RFC3339)
}

// A transfer updates history without installing a new station, changing
// permissions, or converting an offline observation into an online one.
func (z *zoneSession) capturePCTransfer(work string, slot int, x *proto.XferStat) {
	if x == nil || slot < 1 || slot > 3 || !validPCTransfer(x, x.Kind, x.Bytes) {
		return
	}
	q := z.telemetry[work]
	q.Slots = slices.Clone(q.Slots)
	i := slices.IndexFunc(q.Slots, func(v workspace.TelemetryObservation) bool { return v.Slot == slot })
	if i < 0 {
		i = len(q.Slots)
		q.Slots = append(q.Slots, workspace.TelemetryObservation{Slot: slot})
	}
	v := &q.Slots[i]
	// A live reading takes precedence over seen. Preserve its other fields,
	// including those outside the small PcStatus view of a fixture.
	var body map[string]json.RawMessage
	if json.Unmarshal(v.Body, &body) == nil && string(body["online"]) == "true" {
		body["last_xfer"], _ = json.Marshal(x)
		v.Body, _ = json.Marshal(body)
	} else {
		data, _ := json.Marshal(proto.PcStatus{Online: true, LastXfer: x})
		if seen, changed := workspace.NextTelemetrySeen(z.now, data, v.Seen); changed {
			v.Seen, _ = json.Marshal(seen)
		}
	}
	z.saveObservation(work, q, slot)
}

// Missing members only issue lookups. A mixed batch retains the last
// successful download, never a sum of bytes or the last requested name.
func (o *recordedJob) pcDownloadSize() int64 {
	if o.Members == nil {
		if o.Job.File != nil {
			return int64(len(o.Job.File.Data))
		}
		return 0
	}
	for i := len(o.Members) - 1; i >= 0; i-- {
		if f := o.Members[i].File; f != nil {
			return int64(len(f.Data))
		}
	}
	return 0
}

func (rec zoneRecord) validPCDownloadStatus() bool {
	o := rec.Outcome
	if o == nil {
		return false
	}
	st, size := o.Job.Status, o.pcDownloadSize()
	if rec.Revision <= 20 || size == 0 {
		return st == nil
	}
	return st != nil && validPCTransfer(st.LastXfer, "get", size) &&
		reflect.DeepEqual(*st, proto.PcStatus{Online: true, LastXfer: st.LastXfer})
}

// A later failure can change the relay's status. Snapshot the observation
// while the last successful GET is still current.
func (s *localSlot) downloadStatus() *proto.PcStatus {
	if s == nil {
		return nil
	}
	st := s.lastStatus()
	if !st.Online || st.LastXfer == nil {
		return nil
	}
	x := *st.LastXfer
	return &proto.PcStatus{Online: true, LastXfer: &x}
}

func (z *zoneSession) checkPCDownload(q zoneInput, slot int, o *recordedJob) bool {
	rec := zoneRecord{Request: q, Revision: zoneRevision, Outcome: o}
	if z.legacyFiles {
		rec.Revision = 13
	} else if z.legacyV20 {
		rec.Revision = 20
	} else if !z.replaying && o != nil && o.pcDownloadSize() > 0 {
		if o.Tree == nil {
			if o.Job.Status != nil {
				return false
			}
			o.Job.Status = z.slots[slot].downloadStatus()
		}
	}
	return rec.validOutcome() && !sensitiveRecord(rec)
}

// Publish the observation only after the caller has accepted the output.
func (z *zoneSession) commitPCDownload(work string, slot int, o *recordedJob) {
	if st := o.Job.Status; st != nil {
		z.capturePCTransfer(work, slot, st.LastXfer)
	}
	if !z.replaying && z.history != nil {
		z.outcome = o
	}
}
