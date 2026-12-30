package wxbridge

import (
	"encoding/json"
	"slices"
	"time"
)

func NativeStamp(t time.Time) json.Number {
	if t.IsZero() {
		return ""
	}
	return peerStamp(t)
}

func NativeTime(n json.Number) (time.Time, bool) {
	if n == "" {
		return time.Time{}, true
	}
	return peerTime([]byte(n))
}

// SavedRoute is the original route.json. The configured default guards
// against a stale agent overriding a later operator choice.
type SavedRoute struct {
	Current string `json:"current"`
	Default string `json:"default"`
}

func (p *route) savedDefault() string {
	for agent := range p.defaults {
		if slices.Contains(p.targets, agent) {
			return agent
		}
	}
	// An explicit slot-one table can omit the roster's preferred agent.
	// Keep the preference intact so a later reload can restore it.
	if p.primary != "" {
		return p.primary
	}
	if len(p.targets) == 1 {
		return p.targets[0]
	}
	return ""
}

func (b *Bridge) SavedRoute(name string, group bool) (SavedRoute, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.peerOwner(name, group)
	if p == nil || len(p.defaults) != 1 {
		return SavedRoute{}, false
	}
	agent := p.savedDefault()
	return SavedRoute{p.current, agent}, agent != "" && slices.Contains(p.targets, p.current)
}

// Restore the selection on a freshly allocated peer. Never infer a
// destination from an OCR title or a slot number supplied by the sender.
func (b *Bridge) RestoreRoute(name string, group bool, saved SavedRoute) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.peerOwner(name, group)
	if p == nil || len(p.defaults) != 1 {
		return false
	}
	agent := p.savedDefault()
	if agent == "" {
		return false
	}
	p.current = agent
	if agent == saved.Default && slices.Contains(p.targets, saved.Current) {
		p.current = saved.Current
	}
	return true
}

type SavedMode struct {
	Manual       bool
	Sequence     uint64
	HaveSequence bool
	Inline       bool
}

func (b *Bridge) SavedMode() SavedMode {
	b.mu.Lock()
	defer b.mu.Unlock()
	return SavedMode{b.mode == "manual", b.modeSeq, b.haveSeq, b.inline}
}

// pause and modeseq.json are independent. A command in a chat may have
// changed the pause flag since the last control request was processed.
func (b *Bridge) RestoreMode(m SavedMode) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.mediaRetry = nil
	b.mode = "auto"
	if m.Manual {
		b.mode = "manual"
	}
	b.modeSeq, b.haveSeq, b.inline = m.Sequence, m.HaveSequence, m.Inline
}

func (o *Outbound) Automatic() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.auto
}

// SetAutomatic changes discovery without replacing outstanding receipts.
func (o *Outbound) SetAutomatic(enabled bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.auto = enabled
}
