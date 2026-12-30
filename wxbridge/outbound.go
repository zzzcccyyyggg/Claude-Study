package wxbridge

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// FileDecision contains only metadata. An offered file must be explicitly
// requested, checked again and queued before it has any retrievable bytes.
type FileDecision struct {
	Status  string   `json:"status"`
	Reason  string   `json:"reason,omitempty"`
	Name    string   `json:"name,omitempty"`
	Peer    string   `json:"peer,omitempty"`
	Media   string   `json:"media,omitempty"`
	ID      string   `json:"id,omitempty"`
	Size    int      `json:"size,omitempty"`
	Choices []string `json:"choices,omitempty"`
}

type fileStamp struct {
	name string
	sum  [sha256.Size]byte
}
type remembered struct {
	stamp fileStamp
	at    time.Time
}
type staged struct {
	peer string
	file Attachment
	at   time.Time
}

// Outbound belongs to one synthetic workspace. Its owner supplies the
// intended recipient after authorization. IDs only identify in-memory items.
type Outbound struct {
	mu          sync.Mutex
	auto        bool
	legacyFiles bool
	seq         uint64
	pending     map[string]staged
	seen        []fileStamp
	recent      map[string][]remembered
}

// SetLegacyFiles only affects events replayed from pre-14 snapshots.
func (o *Outbound) SetLegacyFiles(value bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.legacyFiles = value
}

func NewOutbound(auto bool) *Outbound {
	return &Outbound{auto: auto, pending: map[string]staged{}, recent: map[string][]remembered{}}
}

// VisibleOutputName filters workspace directory entries before ownership
// notices or a manual selector can expose their names.
func VisibleOutputName(name string) bool { return safeOutputName(name) && !heldName(name) }

// Check distinguishes automatic discovery, a reply mentioning a file, and
// an explicit /get. None of the three suppresses name or content checks.
func (o *Outbound) Check(now time.Time, peer, how string, file Attachment) FileDecision {
	return o.inspect(now, peer, how, file, false, false)
}

// CheckPolled is only for an authorized, verified directory download whose
// OutputPoller.Finish returned "new". That poller's 500 entries include
// skips and unchanged content. The in-memory history also sees station
// deliveries, so consulting it again could suppress a new directory entry.
// The normal content, confirmation and recipient checks still apply.
func (o *Outbound) CheckPolled(now time.Time, peer string, file Attachment) FileDecision {
	return o.inspect(now, peer, "auto", file, true, false)
}

// CheckDirectory accepts a verified workspace file. For auto, the caller
// must first commit a new download through OutputPoller.Finish. A staging
// fault is only observable when a copy actually needs to be queued.
func (o *Outbound) CheckDirectory(now time.Time, peer, how string, file Attachment, stageFailed bool) FileDecision {
	return o.inspect(now, peer, how, file, how == "auto", stageFailed)
}

func (o *Outbound) inspect(now time.Time, peer, how string, file Attachment, polled, stageFailed bool) FileDecision {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.expire(now)
	d := FileDecision{Peer: peer, Status: "drop"}
	if !validLabel(peer) {
		d.Peer = ""
		d.Reason = "invalid-peer"
		return d
	}
	if how != "auto" && how != "mention" && how != "get" {
		d.Reason = "invalid-request"
		return d
	}
	if !safeOutputName(file.Name) || heldName(file.Name) {
		d.Status, d.Reason = "held", "name"
		return d
	}
	d.Name, d.Size = file.Name, len(file.Data)
	media, reason, confirm := checkOutputVersion(file, o.legacyFiles)
	if reason != "" {
		d.Status, d.Reason = "held", reason
		return d
	}
	d.Media = media
	stamp := fileStamp{file.Name, sha256.Sum256(file.Data)}
	if how == "auto" && !polled && slices.Contains(o.seen, stamp) {
		d.Reason = "duplicate"
		return d
	}
	if how == "mention" {
		for _, old := range o.recent[peer] {
			if old.stamp == stamp && now.Sub(old.at) < 10*time.Minute {
				d.Reason = "duplicate"
				return d
			}
		}
	}
	o.seen = append(o.seen, stamp)
	if len(o.seen) > 500 {
		o.seen = o.seen[1:]
	}
	if how != "get" && (confirm || !o.auto) {
		d.Status, d.Reason = "offered", "manual"
		if confirm {
			d.Reason = "confirmation"
		}
		return d
	}
	if stageFailed {
		d.Status, d.Reason = "failed", "stage"
		return d
	}
	o.seq++
	d.Status, d.ID = "queued", fmt.Sprint("file-", o.seq)
	o.pending[d.ID] = staged{peer, Attachment{Name: file.Name, Data: bytes.Clone(file.Data)}, now}
	history := append(o.recent[peer], remembered{stamp, now.Truncate(time.Second)})
	if len(history) > 100 {
		history = history[1:]
	}
	o.recent[peer] = history
	return d
}

// Take consumes one staged copy. Wrong recipients cannot remove it.
func (o *Outbound) Take(now time.Time, peer, id string) (Attachment, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.expire(now)
	q, ok := o.pending[id]
	if !ok || q.peer != peer {
		return Attachment{}, false
	}
	delete(o.pending, id)
	return q.file, true
}

// Cancel is a fixture event corresponding to dropping a staged copy.
// It has no effect on already consumed bytes or other recipients.
func (o *Outbound) Cancel(peer, id string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	q, ok := o.pending[id]
	if !ok || q.peer != peer {
		return false
	}
	delete(o.pending, id)
	return true
}

// Revoke removes all outstanding copies for a withdrawn recipient.
func (o *Outbound) Revoke(peer string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	count := 0
	for id, q := range o.pending {
		if q.peer == peer {
			delete(o.pending, id)
			count++
		}
	}
	delete(o.recent, peer)
	return count
}

func (o *Outbound) Expire(now time.Time) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.expire(now)
}
func (o *Outbound) expire(now time.Time) int {
	count := 0
	for id, q := range o.pending {
		if now.Sub(q.at) > 24*time.Hour {
			delete(o.pending, id)
			count++
		}
	}
	// got.json retains the last 100 deliveries per recipient. The ten
	// minute window affects mention matching only, not the stored ledger.
	return count
}

// GetLegacy replays snapshots recorded with Go's simple folding. Exact
// matching wins, then case-insensitive equality, then a unique substring.
// Empty or ambiguous selectors return metadata only, in caller order.
func (o *Outbound) GetLegacy(now time.Time, peer, want string, files []Attachment) FileDecision {
	d, file := PlanLegacyGet(peer, want, files)
	if d.Status == "candidate" {
		return o.Check(now, peer, "get", file)
	}
	return d
}

// PlanLegacyGet resolves a selector without consuming a file ID. Data is
// borrowed from files, so the caller must supply only authorized offers.
func PlanLegacyGet(peer, want string, files []Attachment) (FileDecision, Attachment) {
	d := FileDecision{Status: "drop", Peer: peer, Reason: "not-found"}
	if !validLabel(peer) {
		d.Reason, d.Peer = "invalid-peer", ""
		return d, Attachment{}
	}
	want = strings.TrimSpace(want)
	if want != "" && !safeOutputName(want) {
		d.Status, d.Reason = "held", "name"
		return d, Attachment{}
	}
	best, hits := 4, 0
	var file Attachment
	for _, a := range files {
		if !safeOutputName(a.Name) {
			continue
		}
		rank := 4
		switch {
		case a.Name == want:
			rank = 1
		case strings.EqualFold(a.Name, want):
			rank = 2
		case strings.Contains(strings.ToLower(a.Name), strings.ToLower(want)):
			rank = 3
		default:
			continue
		}
		if rank > best {
			continue
		}
		if rank < best {
			best, hits = rank, 0
			d.Choices = nil
		}
		hits++
		file = a
		if !heldName(a.Name) && len(d.Choices) < 10 {
			d.Choices = append(d.Choices, a.Name)
		}
	}
	switch {
	case want == "":
		d.Reason = "list"
	case hits > 1:
		d.Reason = "ambiguous"
	case hits == 1:
		return FileDecision{Peer: peer, Status: "candidate", Name: file.Name}, file
	}
	return d, Attachment{}
}
