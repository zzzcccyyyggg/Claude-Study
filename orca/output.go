package orca

import (
	"crypto/sha256"
	"strings"
	"sync"
	"time"
)

// OutputPoller is the automatic receiver for one isolated output namespace.
// The zero value first takes a baseline. The caller supplies the clock, full
// listings and verified fetch outcomes. No files or timers are opened here.
type OutputPoller struct {
	mu       sync.Mutex
	scanner  FileScanner
	started  bool
	next     time.Time
	failures int
	reported string
	pending  map[FileMeta]bool
	tries    map[string]int
	ledger   []outputEntry
}

type outputEntry struct {
	meta       FileMeta
	digest     [sha256.Size]byte
	hasContent bool
}

type OutputRound struct {
	Polled   bool
	Baseline bool
	Report   bool
	Ready    []FileMeta
	Failures int
	Next     time.Time
}

type OutputResult struct {
	Action string // new, duplicate, retry, failed
	Tries  int    // consecutive failed fetches, including a terminal attempt
}

func outputName(f FileMeta) bool {
	return validFile(f) && len(f.Name) <= 200 && !strings.HasPrefix(f.Name, ".")
}

func (p *OutputPoller) known(f FileMeta) bool {
	for _, v := range p.ledger {
		if v.meta == f {
			return true
		}
	}
	return false
}

func (p *OutputPoller) add(v outputEntry) {
	p.ledger = append(p.ledger, v)
	if len(p.ledger) > historyLimit {
		p.ledger = p.ledger[1:]
	}
	delete(p.pending, v.meta)
}

func (p *OutputPoller) Due(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.next.IsZero() || !now.Before(p.next)
}

// Poll accepts a successful list with code "", a disabled channel with
// "not-configured", or a list failure with its error code. Early calls are
// inert. Report marks the first failure or a change of the failure code.
// Complete every ready item before the next due round.
func (p *OutputPoller) Poll(now time.Time, items []FileMeta, code string) OutputRound {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := OutputRound{Failures: p.failures, Next: p.next}
	if !p.next.IsZero() && now.Before(p.next) {
		return r
	}
	r.Polled = true
	clear(p.pending)
	p.next = now.Add(10 * time.Second)
	if code != "" {
		if code != "not-configured" {
			delay := [...]int{10, 30, 60, 120, 300}
			p.next = now.Add(time.Duration(delay[min(p.failures, len(delay)-1)]) * time.Second)
			p.failures++
			r.Report = p.reported != code
			p.reported = code
		}
		r.Failures, r.Next = p.failures, p.next
		return r
	}
	p.failures, p.reported = 0, ""
	r.Failures, r.Next = 0, p.next
	r.Baseline = !p.started
	p.started = true
	counts := make(map[string]int, len(items))
	for _, f := range items {
		counts[f.Name]++
	}
	current := make([]FileMeta, 0, len(items))
	for _, f := range items {
		if !outputName(f) || counts[f.Name] != 1 || p.known(f) {
			continue
		}
		if r.Baseline {
			p.add(outputEntry{meta: f})
		} else {
			current = append(current, f)
		}
	}
	if !r.Baseline {
		r.Ready = p.scanner.Scan(now, current)
		p.pending = make(map[FileMeta]bool, len(r.Ready))
		for _, f := range r.Ready {
			p.pending[f] = true
		}
	}
	return r
}

// Skip records metadata alone, e.g. for an unclaimed or blocked output.
func (p *OutputPoller) Skip(item FileMeta) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.pending[item] {
		return ErrNotReady
	}
	p.add(outputEntry{meta: item})
	return nil
}

// Remember records a verified manual transfer. Manual reads remain possible
// even when this exact metadata was already processed automatically.
func (p *OutputPoller) Remember(item FileMeta, content []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !outputName(item) || item.Size != int64(len(content)) {
		return ErrInvalid
	}
	delete(p.tries, item.Name)
	p.add(outputEntry{meta: item, digest: sha256.Sum256(content), hasContent: true})
	return nil
}

// Finish consumes one candidate. A changed name or stamp cannot complete
// a pending fetch. A failed fetch supplies an error code instead of bytes.
// A new digest still requires the caller's ownership and content checks.
func (p *OutputPoller) Finish(item FileMeta, content []byte, code string) (OutputResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.pending[item] {
		return OutputResult{}, ErrNotReady
	}
	if code != "" {
		if p.tries == nil {
			p.tries = make(map[string]int)
		}
		p.tries[item.Name]++
		tries := p.tries[item.Name]
		if tries >= 3 || code == "not-found" || code == "too-big" {
			delete(p.tries, item.Name)
			p.add(outputEntry{meta: item})
			return OutputResult{Action: "failed", Tries: tries}, nil
		}
		delete(p.pending, item)
		return OutputResult{Action: "retry", Tries: tries}, nil
	}
	if item.Size != int64(len(content)) {
		return OutputResult{}, ErrInvalid
	}
	delete(p.tries, item.Name)
	digest := sha256.Sum256(content)
	action := "new"
	for _, old := range p.ledger {
		if old.hasContent && old.meta.Name == item.Name && old.digest == digest {
			action = "duplicate"
			break
		}
	}
	p.add(outputEntry{meta: item, digest: digest, hasContent: true})
	return OutputResult{Action: action}, nil
}
