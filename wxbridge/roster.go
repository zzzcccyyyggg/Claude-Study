package wxbridge

import (
	"fmt"
	"maps"
	"slices"
)

// HoldChannels prevents stale control files from authorizing new input
// while an installation change is waiting for a successful roster write.
// It preserves the current selection, preferences and roster signature.
func (b *Bridge) HoldChannels(private, groups bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.holdPrivate, b.holdGroups = private, groups
}

func (b *Bridge) channelHeld(p *route) bool {
	if p.group() {
		return b.holdGroups
	}
	return b.holdPrivate
}

// Contacts and groups have independent stable numbering. Retiring an old
// label never releases its thread number to a different name.
type labelSlots struct {
	ids  map[string]uint64
	last uint64
}

func (l *labelSlots) assign(name string, group bool) string {
	if l.ids == nil {
		l.ids = make(map[string]uint64)
	}
	n, ok := l.ids[name]
	if !ok {
		l.last++
		n = l.last
		l.ids[name] = n
	}
	switch {
	case group:
		return fmt.Sprintf("-g%d", n)
	case n == 1:
		return ""
	default:
		return fmt.Sprintf("-%d", n)
	}
}
func (l *labelSlots) trim(live map[string]*route, group bool) {
	for len(l.ids) > 64 {
		oldest := ""
		for name, id := range l.ids {
			p := live[name]
			if (p == nil || p.group() != group) && (oldest == "" || id < l.ids[oldest]) {
				oldest = name
			}
		}
		if oldest == "" {
			return
		}
		delete(l.ids, oldest)
	}
}

// ReloadControl replaces the roster without transferring chat history or
// outstanding confirmations between owners. Invalid input changes nothing.
// As on a restart, per-session model overrides revert to the saved profile.
func (b *Bridge) ReloadControl(raw []byte) error {
	return ControlReader{}.Reload(b, raw)
}

func (reader ControlReader) Reload(b *Bridge, raw []byte) error {
	return reader.reloadControl(b, raw, false)
}

// ReloadControlLegacy reproduces the pre-v15 replay order: pending work
// was filtered against the built-in target names before connection setup.
func (b *Bridge) ReloadControlLegacy(raw []byte) error {
	return ControlReader{LiteralGroupNames: true}.reloadControl(b, raw, true)
}

func (reader ControlReader) reloadControl(b *Bridge, raw []byte, legacy bool) error {
	next, err := reader.New(raw)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	old := make(map[string]*route)
	for _, p := range b.routes {
		old[p.name] = p
	}
	live := make(map[string]*route)
	for _, p := range next.routes {
		live[p.name] = p
		if p.group() {
			p.suffix = b.groupSlots.assign(p.name, true)
		} else {
			p.suffix = b.privateSlots.assign(p.name, false)
		}
		prev := old[p.name]
		if prev == nil || prev.group() != p.group() {
			continue
		}
		p.seen, p.screen = prev.seen, prev.screen
		if legacy {
			if _, unchanged := prev.defaults[p.current]; unchanged && slices.Contains(p.targets, prev.current) {
				p.current = prev.current
			}
		} else {
			// Resolve the configured default against the same stable slot's
			// target table before checking route.json, queued input or busy
			// threads. An offline probe can leave that table in place.
			if p.suffix == "" && prev.suffix == "" && prev.primary != "" {
				p.targets, p.primary, p.engines = slices.Clone(prev.targets), prev.primary, maps.Clone(prev.engines)
				for name := range p.prefs {
					if p.engine(name) != name {
						delete(p.prefs, name)
					}
				}
			}
			p.current = p.savedDefault()
			if prev.savedDefault() == p.current && slices.Contains(p.targets, prev.current) {
				p.current = prev.current
			}
		}
		if !p.group() && prev.batch != nil && (prev.batch.agent == "" || slices.Contains(p.targets, prev.batch.agent)) {
			p.batch = prev.batch
		}
		for _, t := range p.targets {
			key := p.thread(t)
			if b.busy[key] {
				next.busy[key] = true
			}
		}
	}
	for _, p := range next.routes {
		prev := old[p.name]
		if p.group() || prev == nil || prev.group() || prev.pending == nil {
			continue
		}
		q := *prev.pending
		source := live[q.peer.name]
		if source == nil || source.group() != q.peer.group() {
			continue
		}
		if source.group() {
			if next.admin != p || source.self != q.peer.self || source.members[fold(q.sender)] != q.sender {
				continue
			}
		} else if source != p || !slices.Contains(p.targets, q.target) {
			continue
		}
		q.peer = source
		p.pending = &q
	}
	b.privateSlots.trim(live, false)
	b.groupSlots.trim(live, true)
	b.routes, b.admin, b.busy = next.routes, next.admin, next.busy
	b.holdPrivate, b.holdGroups = false, false
	b.mediaRetry = nil
	b.notices = next.notices
	return nil
}
