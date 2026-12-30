package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"unicode/utf8"
)

// ErrPortObservation indicates insufficient inventory data for automatic selection.
var ErrPortObservation = errors.New("端口占用信息无效")

func panelPortNumber(raw json.RawMessage) (int, bool) {
	var v any
	if json.Unmarshal(raw, &v) == nil {
		switch value := v.(type) {
		case string:
			return commandPort(value)
		case float64:
			if panelWhole(value, 9999) {
				return commandPort(strconv.Itoa(int(value)))
			}
		}
	}
	return 0, false
}

// PlanPanelPort plans a single set-port command for an existing workspace.
// Explicit ports are checked against the group here and against current
// occupancy when applied. Automatic selection uses only the supplied report.
func PlanPanelPort(id string, body json.RawMessage, group int, records []Record, report InventoryReport) ([]PanelStep, error) {
	return planPanelPort(id, body, group, records, func() (InventoryReport, error) { return report, nil })
}

// A failed inventory request is distinct from a successful but malformed
// observation. Neither condition should prevent an explicit port plan.
var ErrPortUnavailable = errors.New("端口占用信息暂时不可用")

func (m *Manager) PlanPortChange(id string, body json.RawMessage) ([]PanelStep, error) {
	return planPanelPort(id, body, m.PortGroup(), m.List(), m.HostInventory)
}

func planPanelPort(id string, body json.RawMessage, group int, records []Record, inventory func() (InventoryReport, error)) ([]PanelStep, error) {
	if !commandID(id) || len(body) > 4096 || len(body) > 0 && (!utf8.Valid(body) || !json.Valid(body)) {
		return nil, ErrInvalid
	}
	if !slices.ContainsFunc(records, func(r Record) bool { return r.ID == id }) {
		return nil, ErrNotFound
	}
	if group < 0 || group > 3 {
		return nil, ErrInvalid
	}
	first := 6768 + 1000*group
	if len(body) != 0 && !bytes.Equal(bytes.TrimSpace(body), []byte("null")) {
		fields, err := panelObject(body)
		if err != nil {
			return nil, ErrInvalid
		}
		if raw, explicit := fields["port"]; explicit {
			port, ok := panelPortNumber(raw)
			if !ok || port < first || port >= first+8 {
				return nil, ErrInvalid
			}
			return panelSteps(nil, []string{"set-port", id, strconv.Itoa(port)})
		}
	}

	report, err := inventory()
	if err != nil {
		return nil, ErrPortUnavailable
	}
	o := report.Occupied
	if report.invalidPorts || o.NSPorts == nil {
		return nil, ErrPortObservation
	}
	taken := make(map[int]bool)
	for _, r := range records {
		// Switching automatically always skips the workspace's own port.
		taken[r.Port] = true
	}
	lists := [][]int{report.Capacity.ReservedPorts, o.HostPorts, o.DeclaredPorts}
	for _, ports := range o.NSPorts {
		lists = append(lists, ports)
	}
	for _, ports := range lists {
		if ports == nil {
			return nil, ErrPortObservation
		}
		for _, port := range ports {
			taken[port] = true
		}
	}
	for port := first; port < first+8; port++ {
		if !taken[port] {
			return panelSteps(nil, []string{"set-port", id, strconv.Itoa(port)})
		}
	}
	return nil, ErrCapacity
}
