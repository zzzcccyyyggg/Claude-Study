package main

import (
	"encoding/base64"
	"encoding/json"

	"wscompute/station"
	"wscompute/wxbridge"
	"wscompute/xfer"
)

// Large out/ files and a native seed's staged copies get their own byte
// budgets. They must never buy extra room for events, inputs or job results.
// All limits include base64 expansion at the corresponding wire layer.
const (
	outputPayloadLimit = xfer.MaxFileSize
	outputStageLimit   = wxbridge.NativeStageLimit
	outputEventLimit   = (outputPayloadLimit+2)/3*4 + 512<<10
	historyWireLimit   = historyLimit + (outputPayloadLimit+outputStageLimit+2)/3*4 + 1024
	storedWireLimit    = (historyWireLimit+32+2)/3*4 + 1<<20
)

// Only a file publication has a body. For large input lines the bytes
// outside that body must still fit the ordinary metadata limit.
func (q zoneInput) outputBytes() int {
	if q.Op == "workspace-output" && q.Output != nil && (q.Output.Action == "put" || q.Output.Action == "seed") {
		return len(q.Output.Data)
	}
	return 0
}

func (q zoneInput) fitsLine(size, normal int) bool {
	if n := q.outputBytes(); n > 0 {
		return n <= outputPayloadLimit && size <= (512<<10)+base64.StdEncoding.EncodedLen(n)
	}
	return size <= normal && (size <= 512<<10 || q.carriesFile())
}

// Measure the metadata with the same empty JSON string that would frame
// the base64 value. This never changes the event being recorded.
func (h *zoneHistory) recordCost(rec zoneRecord) (metadata, payload int, ok bool) {
	if n := rec.Request.outputBytes(); n > station.InlineBytes {
		if rec.Revision < 19 || n > outputPayloadLimit-h.outputBytes {
			return 0, 0, false
		}
		v := *rec.Request.Output
		v.Data = []byte{}
		rec.Request.Output = &v
		payload = n
	}
	raw, err := json.Marshal(rec)
	return len(raw) + 1, payload, err == nil
}

func (h *zoneHistory) charge(rec zoneRecord) bool {
	size, n, ok := h.recordCost(rec)
	if !ok || size > historyLimit-256-h.used {
		return false
	}
	h.used += size
	h.outputBytes += n
	h.encodedOutputs += base64.StdEncoding.EncodedLen(n)
	return true
}

// Native files are in the first record. Count only validated transfer
// paths. JSON documents and unrelated blobs retain the original budget.
func (h *zoneHistory) chargeSeed() bool {
	var files wxbridge.BridgeTree
	var seed any
	switch {
	case h.Host != nil && h.Bridge == nil:
		seed, files = h.Host, h.Host.Files
	case h.Bridge != nil && h.Host == nil:
		seed, files = h.Bridge, h.Bridge.Files
	default:
		return false
	}
	var bodies, staged, encoded int
	if h.SeedRevision >= 19 {
		for key, data := range files {
			out, stage := wxbridge.LargeOutputUsage(key, len(data))
			bodies += out
			staged += stage
			encoded += base64.StdEncoding.EncodedLen(out + stage)
		}
	}
	if bodies > outputPayloadLimit || staged > outputStageLimit {
		return false
	}
	raw, err := json.Marshal(seed)
	if err != nil || len(raw) < encoded || len(raw)-encoded+16 > historyLimit-64*1024 {
		return false
	}
	h.used = len(raw) - encoded + 16
	h.outputBytes, h.encodedOutputs = bodies, encoded
	return true
}
