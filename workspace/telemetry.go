package workspace

import (
	"encoding/json"
	"slices"
	"time"
	"wscompute/proto"
)

// Only supplied metadata is displayed. These fields do not participate in
// authorization, pairing, station choice, limit enforcement or scheduling.
type TelemetryFields struct {
	Version            string            `json:"version,omitempty"`
	UpdateVersion      string            `json:"updateVersion,omitempty"`
	Reason             string            `json:"reason,omitempty"`
	Queue              *int64            `json:"queue,omitempty"`
	UsedMB             *int64            `json:"used_mb,omitempty"`
	LimitMB            *int64            `json:"limit_mb,omitempty"`
	RTTms              *int64            `json:"rtt_ms,omitempty"`
	Since              string            `json:"since,omitempty"`
	LastOnline         string            `json:"lastOnline,omitempty"`
	LastXfer           *proto.XferStat   `json:"last_xfer,omitempty"`
	VMWebSharing       *bool             `json:"vm_web_sharing,omitempty"`
	VMDesktopConnected *bool             `json:"vm_desktop_connected,omitempty"`
	Workload           *proto.Workload   `json:"workload,omitempty"`
	Pending            *TelemetryPending `json:"pending,omitempty"`
}

type TelemetryPending struct {
	Expires     string `json:"expires"`
	PairID      string `json:"pairId,omitempty"`
	Expired     bool   `json:"expired,omitempty"`
	StationDays *int   `json:"stationDays,omitempty"`
}

// A boolean observation replaces the original identifier comparison.
type TelemetryOffer struct {
	Expires     string `json:"expires"`
	Matched     bool   `json:"matched,omitempty"`
	StationDays *int   `json:"stationDays,omitempty"`
}

type TelemetryObservation struct {
	Slot        int             `json:"slot"`
	Body        json.RawMessage `json:"body,omitempty"`
	Unavailable bool            `json:"unavailable,omitempty"`
	Seen        json.RawMessage `json:"seen,omitempty"`
	Pending     *TelemetryOffer `json:"pending,omitempty"`
}

type TelemetryFixture struct {
	MaxStations    int                    `json:"maxStations,omitempty"`
	WindowsVersion string                 `json:"windowsVersion,omitempty"`
	MacVersion     string                 `json:"macVersion,omitempty"`
	MacBytes       int64                  `json:"macBytes,omitempty"`
	Slots          []TelemetryObservation `json:"slots,omitempty"`
}

type TelemetrySeen struct {
	LastOnline string          `json:"lastOnline,omitempty"`
	LastXfer   *proto.XferStat `json:"lastXfer,omitempty"`
}

func telemetryTime(text string) (time.Time, bool) {
	if len(text) != 20 || text[19] != 'Z' {
		return time.Time{}, false
	}
	t, e := time.Parse("2006-01-02T15:04:05Z", text)
	return t, e == nil && t.Year() > 0
}

// ReadTelemetrySeen recovers valid items independently from a synthetic
// history object. Malformed or unreadable observations yield an empty view.
func ReadTelemetrySeen(raw []byte) TelemetrySeen {
	m := telemetryObject(raw)
	r := TelemetrySeen{LastXfer: telemetryTransfer(m["lastXfer"])}
	if s := telemetryString(m["lastOnline"]); s != "" {
		if _, ok := telemetryTime(s); ok {
			r.LastOnline = s
		}
	}
	return r
}

// NextTelemetrySeen returns a proposed history snapshot and whether it
// changed. It never writes a file. A transfer change bypasses the minute
// interval, including when the previous clock was ahead of this one.
func NextTelemetrySeen(now time.Time, body, seen []byte) (TelemetrySeen, bool) {
	now = now.UTC().Truncate(time.Second)
	old := ReadTelemetrySeen(seen)
	m := telemetryObject(body)
	if on := telemetryValue[bool](m["online"]); on == nil || !*on {
		return old, false
	}
	x := telemetryTransfer(m["last_xfer"])
	changed := x != nil && (old.LastXfer == nil || *x != *old.LastXfer)
	if last, ok := telemetryTime(old.LastOnline); ok && !changed && !now.Before(last) && now.Sub(last) < time.Minute {
		return old, false
	}
	if x == nil {
		x = old.LastXfer
	}
	return TelemetrySeen{LastOnline: now.Format(time.RFC3339), LastXfer: x}, true
}

func (q TelemetryFixture) index() ([4]TelemetryObservation, error) {
	var slots [4]TelemetryObservation
	if q.MaxStations < 0 || q.MaxStations > 3 || len(q.Slots) > 3 {
		return slots, ErrInvalid
	}
	for _, v := range q.Slots {
		if v.Slot < 1 || v.Slot > 3 || slots[v.Slot].Slot != 0 || v.Unavailable && len(v.Body) != 0 ||
			len(v.Body) > proto.MaxFrame || len(v.Seen) > proto.MaxFrame {
			return slots, ErrInvalid
		}
		slots[v.Slot] = v
	}
	return slots, nil
}

func (q TelemetryFixture) merge(row *ComputeSlot, observation TelemetryObservation, now time.Time) {
	// A manager-issued offer takes precedence over a detached observation.
	if row.Pending != nil {
		if exp, ok := telemetryTime(row.Pending.Expires); ok && !exp.After(now) {
			row.Pending.Expired, row.Waiting = true, false
		}
	} else if p := observation.Pending; p != nil {
		if exp, ok := telemetryTime(p.Expires); ok {
			pending := &TelemetryPending{Expires: p.Expires, Expired: !exp.After(now)}
			if p.StationDays != nil && *p.StationDays >= 0 && *p.StationDays <= 3650 {
				days := *p.StationDays
				pending.StationDays = &days
			}
			row.Pending = pending
			row.Waiting = p.Matched && !pending.Expired
		}
	}
	if row.Expires != nil {
		exp, ok := telemetryTime(*row.Expires)
		row.Expired = row.Expired || ok && !exp.After(now)
	}
	if (row.Paired || row.Slot == 1) && (observation.Unavailable || len(observation.Body) > 0) {
		b := readTelemetryBody(observation.Body)
		row.Online = b.Online
		row.Paused = b.Paused
		b.Pending = row.Pending
		row.TelemetryFields = b.TelemetryFields
		if b.Online {
			row.UpdateVersion = q.updateFor(b)
		}
	}
	if !row.Online || row.Paused || row.Expired {
		row.Effective = []string{}
	}
	seen := ReadTelemetrySeen(observation.Seen)
	if row.Online && len(observation.Body) != 0 {
		row.LastOnline = now.Format(time.RFC3339)
	} else if row.Paired {
		row.LastOnline = seen.LastOnline
	}
	if row.Paired && row.LastXfer == nil {
		row.LastXfer = seen.LastXfer
	}
}

// ComputeTelemetry overlays a detached inventory. Only the first slot is
// projected to the legacy top level, even when a different slot is selected.
func (m *Manager) ComputeTelemetry(id string, now time.Time, q TelemetryFixture) (ComputeStatus, error) {
	return m.computeTelemetry(id, now, q, false)
}

// ComputeTelemetryAllSlots considers pending offers before filtering by
// maximum. Earlier transcripts used ComputeTelemetry's prefiltered rows.
func (m *Manager) ComputeTelemetryAllSlots(id string, now time.Time, q TelemetryFixture) (ComputeStatus, error) {
	return m.computeTelemetry(id, now, q, true)
}

func (m *Manager) computeTelemetry(id string, now time.Time, q TelemetryFixture, allSlots bool) (ComputeStatus, error) {
	slots, err := q.index()
	if err != nil || now.UTC().Year() < 1 || now.UTC().Year() > 9999 {
		return ComputeStatus{}, ErrInvalid
	}
	out, err := m.computeStatus(id, allSlots)
	if err != nil {
		return ComputeStatus{}, err
	}
	if q.MaxStations > 0 {
		out.MaxStations = q.MaxStations
	}
	rows := make([]ComputeSlot, 0, len(out.Stations))
	for _, r := range out.Stations {
		q.merge(&r, slots[r.Slot], now.UTC().Truncate(time.Second))
		if r.Slot <= out.MaxStations || r.Paired || r.Waiting {
			rows = append(rows, r)
		}
	}
	out.Stations = rows
	first := rows[0]
	out.TelemetryFields = first.TelemetryFields
	out.Online, out.Paused, out.Waiting = first.Online, first.Paused, first.Waiting
	out.Effective = slices.Clone(first.Effective)
	if !first.Online {
		out.Station = []string{}
	}
	return out, nil
}
