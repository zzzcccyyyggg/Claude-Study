package wxbridge

import (
	"encoding/json"
	"strings"
)

// NotifyFixture describes one synthetic registration on a desktop session
// bus. A passive service has no diagnostic callback or early-stop predicate.
type NotifyFixture struct {
	Bus     string       `json:"bus,omitempty"`
	Seconds int          `json:"seconds,omitempty"`
	Passive bool         `json:"passive,omitempty"`
	Events  []NotifyCall `json:"events,omitempty"`
}

// NotifyCall uses relative milliseconds. A missing method denotes Notify.
// Metadata and action arguments never appear in NotifyResult. Timeout is
// the per-notification display hint, not the diagnostic round's deadline.
type NotifyCall struct {
	AtMS     int                        `json:"at_ms"`
	Method   string                     `json:"method,omitempty"`
	Replaces uint32                     `json:"replaces,omitempty"`
	ID       uint32                     `json:"id,omitempty"`
	App      string                     `json:"app,omitempty"`
	Icon     string                     `json:"icon,omitempty"`
	Summary  string                     `json:"summary,omitempty"`
	Body     string                     `json:"body,omitempty"`
	Actions  []string                   `json:"actions,omitempty"`
	Hints    map[string]json.RawMessage `json:"hints,omitempty"`
	Timeout  int32                      `json:"timeout,omitempty"`
}

// NotifyResult is an aggregate. Logged counts simulated JSONL appends; no
// notification is written to disk. Closed lists requests, not deletions.
type NotifyResult struct {
	NotifyReport
	State        string   `json:"state"`
	Name         string   `json:"name,omitempty"`
	Path         string   `json:"path,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	Information  []string `json:"information,omitempty"`
	Closed       []uint32 `json:"closed"`
	Checks       int      `json:"checks"`
	Logged       int      `json:"logged"`
	Callbacks    int      `json:"callbacks"`
	Removed      bool     `json:"removed"`
	Released     bool     `json:"released"`
}

func (f NotifyFixture) valid() bool {
	if f.Seconds < 0 || f.Seconds > 180 || len(f.Events) > 1024 {
		return false
	}
	last := 0
	for _, e := range f.Events {
		if e.AtMS < last {
			return false
		}
		last = e.AtMS
		switch e.Method {
		case "", "Notify":
			if e.ID != 0 {
				return false
			}
		case "GetCapabilities", "GetServerInformation", "interrupt", "CloseNotification":
			if e.Replaces != 0 || e.App != "" || e.Summary != "" || e.Body != "" || e.Icon != "" ||
				e.Actions != nil || e.Hints != nil || e.Timeout != 0 || (e.Method != "CloseNotification" && e.ID != 0) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// DiagnoseNotifications models one foreground or background round. There
// is no shared registration, real clock, bus, log or callback. Equal-time
// calls keep input order and precede a periodic check. Deadlines win ties.
func DiagnoseNotifications(f NotifyFixture, samples []string) (NotifyResult, error) {
	if !f.valid() || len(samples) > 128 {
		return NotifyResult{}, errSample
	}
	r := NotifyResult{NotifyReport: NotifyReport{IDs: []uint32{}}, Closed: []uint32{}}
	if !f.Passive {
		r.Expected = 6
	}
	switch f.Bus {
	case "missing", "unavailable":
		r.State = f.Bus
		return r, nil
	case "", "primary", "already", "busy":
		r.Name = "org.freedesktop.Notifications"
	default:
		return NotifyResult{}, errSample
	}
	if f.Bus == "busy" {
		r.State = "busy"
		return r, nil
	}
	r.Path = "/org/freedesktop/Notifications"
	r.State = "timeout"
	r.EndMS = f.Seconds * 1000
	if r.EndMS == 0 {
		r.EndMS = 180000
	}

	// Only an exact normalized body counts. Such a candidate also has a
	// perfect comparison score. Keep the first tie, including an empty key.
	reference := make(map[string]string, len(samples))
	for _, s := range samples {
		key := ComparisonText(s)
		if _, ok := reference[key]; !ok {
			reference[key] = NormalizeText(s)
		}
	}
events:
	for _, e := range f.Events {
		if e.AtMS >= r.EndMS {
			break
		}
		switch e.Method {
		case "interrupt":
			r.EndMS = e.AtMS
			r.State = "interrupted"
			break events
		case "GetCapabilities":
			r.Capabilities = []string{"body"}
		case "GetServerInformation":
			r.Information = []string{"wxbridge-diag", "wxbridge", "0.1", "1.2"}
		case "CloseNotification":
			r.Closed = append(r.Closed, e.ID)
		case "", "Notify":
			r.Received++
			r.Logged++
			id := e.Replaces
			if id == 0 {
				id = uint32(r.Received)
			}
			r.IDs = append(r.IDs, id)
			if f.Passive {
				continue
			}
			r.Callbacks++
			if value, ok := reference[ComparisonText(e.Body)]; ok && NormalizeText(e.Body) == value {
				r.Complete++
			}
			if strings.Contains(e.Body, "条]") || strings.Contains(strings.ToLower(e.Body), "messages]") {
				r.Merged++
			}
			if r.Received == r.Expected {
				firstCheck := max(1, (e.AtMS+499)/500) * 500
				if end := firstCheck + 3000; end < r.EndMS {
					r.EndMS = end
					r.State = "complete"
				}
			}
		}
	}
	if !f.Passive {
		r.Checks = max(0, r.EndMS-1) / 500
		if r.State == "complete" {
			r.Checks++
		}
	}
	r.Removed = true
	r.Released = true
	return r, nil
}
