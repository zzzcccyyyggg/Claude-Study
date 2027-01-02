package workspace

import (
	"errors"
	"reflect"
	"strings"
	"time"
)

// These counters belong to a live Manager, never a native file, allocation
// number or event. An ordinary fixture can reuse a slot without a pair ID.
type panelStationSerial struct {
	choice uint64
	slot   [4]uint64
}

type panelStationKey struct {
	manager                  *Manager
	allocation, choice, slot uint64
	current                  int
	mode, grant              string
	expires                  time.Time
}

// PanelStationEdit is a detached precondition, not a grant to edit a station.
// Its contents have no representation in the browser or saved events.
type PanelStationEdit struct {
	key  panelStationKey
	view DesktopStation
}

var ErrStaleStation = errors.New("站点或设置已变化")

func (e PanelStationEdit) Same(other PanelStationEdit) bool {
	return e.key == other.key && e.Matches(other.view)
}

func (e PanelStationEdit) Matches(d DesktopStation) bool {
	return reflect.DeepEqual(e.view, d)
}

func (m *Manager) panelStationLocked(d DesktopStation) PanelStationEdit {
	u := m.records[d.ID]
	s := &u.stations
	return PanelStationEdit{key: panelStationKey{
		manager: m, allocation: u.generation, choice: u.panelEdits.choice, slot: u.panelEdits.slot[d.Slot],
		current: s.current(), mode: s.mode, grant: strings.Join(s.grant, ","), expires: s.expiry[d.Slot],
	}, view: d}
}

// PanelStationSnapshot reads the pairing, current choice and preferences
// together. No running workstation, process or clock is consulted.
func (m *Manager) PanelStationSnapshot(work string, slot int) (PanelStationEdit, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, err := m.desktopLocked(work, slot)
	if err != nil {
		return PanelStationEdit{}, false
	}
	return m.panelStationLocked(v), true
}
