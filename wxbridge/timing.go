package wxbridge

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// TimingMarks follows a single acknowledgement until its text is confirmed.
// A zero time is missing. Unix second zero is an actual observation.
type TimingMarks struct {
	Seen, Queued, Started time.Time
	Early                 bool
}

// QueueTiming applies after admission. The queue depth excludes this item.
// A backoff ending exactly at admission does not suppress an early reply.
func QueueTiming(seen, queued, retryAt time.Time, ahead int) TimingMarks {
	if queued.IsZero() || ahead < 0 {
		return TimingMarks{}
	}
	return TimingMarks{Seen: seen, Queued: queued, Early: ahead == 0 && (retryAt.IsZero() || !queued.Before(retryAt))}
}

// Submitted records the first successful handoff, never an attempt to open
// the backend. An already generated early acknowledgement owns its marks.
func (m TimingMarks) Submitted(now time.Time) TimingMarks {
	if !m.Early && m.Started.IsZero() {
		m.Started = now
	}
	return m
}

// Timing contains whole seconds. Missing intervals differ from zero seconds.
type Timing struct {
	Read *int64 `json:"read,omitempty"`
	Send *int64 `json:"send,omitempty"`
	Ack  int64  `json:"ack"`
	At   int64  `json:"at"`
}

func timingWall(t time.Time) float64 {
	return float64(t.Unix()) + float64(t.Nanosecond())/1e9
}

func timingSeconds(end, start float64) int64 {
	return max(0, int64(math.RoundToEven(end-start)))
}

// Measure is called on confirmed text delivery, including a reply that
// replaced an unsent acknowledgement. Nil leaves the previous timing intact.
func (m TimingMarks) Measure(now time.Time) *Timing {
	if now.IsZero() {
		return nil
	}
	at := timingWall(now)
	out := &Timing{At: int64(at)}
	var base float64
	switch {
	case m.Early && !m.Queued.IsZero():
		base = timingWall(m.Queued)
		out.Ack = timingSeconds(at, base)
	case !m.Started.IsZero():
		started := timingWall(m.Started)
		base = started
		// The normal handoff uses "queued or started", including an
		// explicit zero Unix timestamp. Early replies use zero directly.
		if !m.Queued.IsZero() && timingWall(m.Queued) != 0 {
			base = timingWall(m.Queued)
		}
		send := timingSeconds(started, base)
		out.Send = &send
		out.Ack = timingSeconds(at, started)
	default:
		return nil
	}
	if !m.Seen.IsZero() {
		read := timingSeconds(base, timingWall(m.Seen))
		out.Read = &read
	}
	return out
}

func (t *Timing) Text() string {
	if t == nil {
		return ""
	}
	var parts []string
	if t.Read != nil {
		parts = append(parts, fmt.Sprintf("认消息 %d 秒", *t.Read))
	}
	if t.Send != nil {
		parts = append(parts, fmt.Sprintf("交给智能体 %d 秒", *t.Send))
	}
	parts = append(parts, fmt.Sprintf("回「已开始处理」%d 秒", t.Ack))
	return "上一条：" + strings.Join(parts, "、")
}

func (t *Timing) Suffix() string {
	if t == nil {
		return ""
	}
	return "；" + t.Text()
}
