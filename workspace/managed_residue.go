package workspace

import (
	"maps"
	"slices"
	"strings"
)

// OwnUnitName tests only the basename and its separator. A similar account
// label or another workspace with a shared prefix must not be attributed.
func OwnUnitName(id, name string) bool {
	if !commandID(id) || !managedName.MatchString(name) {
		return false
	}
	suffix, ok := strings.CutPrefix(name, id)
	return ok && (suffix == "" || strings.IndexByte("-.@", suffix[0]) >= 0)
}

// ResidueObservation contains logical categories and synthetic lookup
// outcomes. The account labels are roles, never operating system names.
type ResidueObservation struct {
	Objects          map[string]bool               `json:"objects"`
	Accounts         map[string]ProcessObservation `json:"accounts"`
	KeepHome         bool                          `json:"keepHome"`
	HomePresent      bool                          `json:"homePresent"`
	FilesHomePresent bool                          `json:"filesHomePresent"`
}

type ResidueReport struct {
	Cleared   []string `json:"cleared"`
	Conflicts []string `json:"conflicts"`
	Remaining []string `json:"remaining"`
}

// ReviewResidue projects a sweep on a private copy and then inventories
// leftovers. Neither the input catalog nor any external state is changed.
func (m *ManagedFiles) ReviewResidue(id string, q ResidueObservation) (ResidueReport, error) {
	objects := []string{"scripts", "egress", "rules", "proxy", "locale", "shell", "desktop", "bridge", "namespace"}
	roles := []string{"files", "egress", "proxy", "owner"}
	if !commandID(id) {
		return ResidueReport{}, ErrInvalid
	}
	for k := range q.Objects {
		if !slices.Contains(objects, k) {
			return ResidueReport{}, ErrInvalid
		}
	}
	for k := range q.Accounts {
		if !slices.Contains(roles, k) {
			return ResidueReport{}, ErrInvalid
		}
	}
	m.mu.RLock()
	entries := maps.Clone(m.entries)
	m.mu.RUnlock()
	var roots []string
	children := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		if parent, _, child := strings.Cut(name, "/"); child {
			children[parent] = append(children[parent], name)
		} else {
			roots = append(roots, name)
		}
	}
	report := ResidueReport{Cleared: []string{}, Conflicts: []string{}, Remaining: []string{}}
	clear := func(name string) {
		delete(entries, name)
		report.Cleared = append(report.Cleared, name)
	}
	conflict := func(name string) { report.Conflicts = append(report.Conflicts, name) }
	for _, name := range roots {
		e := entries[name]
		if !OwnUnitName(id, name) || e.Kind != "file" {
			continue
		}
		if !e.managed() || e.Blocked {
			conflict(name)
		} else {
			clear(name)
		}
	}
	for _, name := range roots {
		dir := entries[name]
		if dir.Kind != "dir" {
			continue
		}
		switch {
		case strings.HasSuffix(name, ".wants"), strings.HasSuffix(name, ".requires"):
			for _, key := range children[name] {
				e := entries[key]
				if e.Kind == "link" && OwnUnitName(id, strings.TrimPrefix(key, name+"/")) {
					if e.Blocked {
						conflict(key)
					} else {
						clear(key)
					}
				}
			}
		case OwnUnitName(id, name) && strings.HasSuffix(name, ".d"):
			// An unmarked, unreadable or blocked child prevents the
			// directory from disappearing. Report the parent only.
			retained := dir.Blocked
			for _, key := range children[name] {
				if e := entries[key]; e.managed() && !e.Blocked {
					clear(key)
				} else {
					retained = true
				}
			}
			if retained {
				conflict(name)
			} else {
				clear(name)
			}
		}
	}
	slices.Sort(report.Cleared)
	slices.Sort(report.Conflicts)
	for _, name := range roots {
		if _, ok := entries[name]; ok && OwnUnitName(id, name) {
			report.Remaining = append(report.Remaining, "unit:"+name)
		}
	}
	for _, category := range objects {
		if q.Objects[category] {
			report.Remaining = append(report.Remaining, "object:"+category)
		}
	}
	if q.HomePresent && !q.KeepHome {
		report.Remaining = append(report.Remaining, "home:owner")
	}
	if q.FilesHomePresent {
		report.Remaining = append(report.Remaining, "home:files")
	}
	for _, role := range roles {
		if role == "owner" && q.KeepHome {
			continue
		}
		if p, ok := q.Accounts[role]; ok && p.Result().OK() {
			report.Remaining = append(report.Remaining, "account:"+role)
		}
	}
	return report, nil
}
