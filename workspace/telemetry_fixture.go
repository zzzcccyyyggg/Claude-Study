package workspace

import (
	"encoding/json"
	"wscompute/proto"
)

// ParseTelemetryFixture accepts one bounded status observation. Gate-specific
// capabilities and policy fields are not accepted on this administration API.
// Optional measurements are filtered independently, just like framed replies.
func ParseTelemetryFixture(raw []byte) (TelemetryFixture, error) {
	var q TelemetryFixture
	if len(raw) == 0 {
		return q, nil
	}
	if len(raw) > proto.MaxFrame {
		return q, ErrInvalid
	}
	var slots []json.RawMessage
	keys, e := requestFields(raw, map[string]any{"maxStations": &q.MaxStations, "slots": &slots,
		"windowsVersion": &q.WindowsVersion, "macVersion": &q.MacVersion, "macBytes": &q.MacBytes})
	if e != nil || len(slots) > 3 || keys["maxStations"] && q.MaxStations < 1 ||
		keys["windowsVersion"] && !telemetryVersion.MatchString(q.WindowsVersion) ||
		keys["macVersion"] && !telemetryVersion.MatchString(q.MacVersion) || q.MacBytes < 0 {
		return TelemetryFixture{}, ErrInvalid
	}
	for _, rawSlot := range slots {
		var v TelemetryObservation
		var pending json.RawMessage
		_, e = requestFields(rawSlot, map[string]any{"slot": &v.Slot, "body": &v.Body, "unavailable": &v.Unavailable,
			"seen": &v.Seen, "pending": &pending})
		if e != nil {
			return TelemetryFixture{}, ErrInvalid
		}
		if pending != nil {
			p := new(TelemetryOffer)
			_, e = requestFields(pending, map[string]any{"expires": &p.Expires, "matched": &p.Matched, "stationDays": &p.StationDays})
			_, valid := telemetryTime(p.Expires)
			if e != nil || !valid || p.StationDays != nil && (*p.StationDays < 0 || *p.StationDays > 3650) {
				return TelemetryFixture{}, ErrInvalid
			}
			v.Pending = p
		}
		if v.Seen != nil {
			if _, err := requestFields(v.Seen, map[string]any{"lastOnline": new(json.RawMessage), "lastXfer": new(json.RawMessage)}); err != nil {
				return TelemetryFixture{}, ErrInvalid
			}
			v.Seen, _ = json.Marshal(ReadTelemetrySeen(v.Seen))
		}
		if v.Body != nil {
			fields := map[string]any{}
			for _, k := range []string{"online", "paused", "version", "reason", "queue", "used_mb", "limit_mb", "since", "rtt_ms", "last_xfer",
				"vm_desktop_connected", "vm_web_sharing", "workload", "vm_files_supported", "update_target"} {
				fields[k] = new(json.RawMessage)
			}
			if _, err := requestFields(v.Body, fields); err != nil {
				return TelemetryFixture{}, ErrInvalid
			}
			v.Body, _ = json.Marshal(readTelemetryBody(v.Body))
		}
		q.Slots = append(q.Slots, v)
	}
	if _, err := q.index(); err != nil {
		return TelemetryFixture{}, err
	}
	return q, nil
}
