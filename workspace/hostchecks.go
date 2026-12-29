package workspace

import "regexp"

// FWFixture is a summary of supplied observations, never command output
// from this host. No field contains a rule, an address or an executable.
type FWFixture struct {
	Unreadable bool              `json:"unreadable,omitempty"`
	Chains     []FWChain         `json:"chains,omitempty"`
	Markers    []FWMarker        `json:"markers,omitempty"`
	Legacy     FWLegacy          `json:"legacy,omitempty"`
	Links      FWLinkObservation `json:"links,omitempty"`
	Refresh    FWRefresh         `json:"refresh,omitempty"`
}

type FWChain struct {
	Family   string `json:"family"`
	Table    string `json:"table"`
	Chain    string `json:"chain"`
	Hook     string `json:"hook"`
	Policy   string `json:"policy"`
	Type     string `json:"type"`
	Owned    bool   `json:"owned,omitempty"`
	FailOut  bool   `json:"failOut,omitempty"`
	FailBack bool   `json:"failBack,omitempty"`
}

// Markers are joined on all three identifiers. A marker lacking a usable
// handle is still evidence of presence, but cannot count as removed.
type FWMarker struct {
	Family      string `json:"family"`
	Table       string `json:"table"`
	Chain       string `json:"chain"`
	Side        string `json:"side"` // out, back, or an unrelated label
	Unremovable bool   `json:"unremovable,omitempty"`
}

type FWLegacy struct {
	Drop     bool `json:"drop"`
	Out      int  `json:"out"`
	Back     int  `json:"back"`
	FailOut  bool `json:"failOut,omitempty"`
	FailBack bool `json:"failBack,omitempty"`
}

type FWLinkObservation struct {
	Unreadable   bool `json:"unreadable,omitempty"`
	MissingTable bool `json:"missingTable,omitempty"`
	Added        int  `json:"added,omitempty"`
	Removed      int  `json:"removed,omitempty"`
	Failed       bool `json:"failed,omitempty"`
}

// Refresh counts are effects already observed in a synthetic fixture.
// A blank observation reports no changes and runs no maintenance.
type FWRefresh struct {
	NetScripts    int  `json:"netScripts,omitempty"`
	CommControl   int  `json:"commControl,omitempty"`
	EgressGuard   int  `json:"egressGuard,omitempty"`
	DNSFile       bool `json:"dnsFile,omitempty"`
	ComputeLimits int  `json:"computeLimits,omitempty"`
	ComputeUnits  int  `json:"computeUnits,omitempty"`
}

type FWLinkReport struct {
	OK      bool  `json:"ok"`
	Table   *bool `json:"table"`
	Wanted  int   `json:"wanted"`
	Added   int   `json:"added"`
	Removed int   `json:"removed"`
}

type FWChainReport struct {
	Table string `json:"table"`
	Chain string `json:"chain"`
	Added int    `json:"added"`
}

type FWCompatReport struct {
	Chains   []FWChainReport `json:"chains"`
	Foreign  int             `json:"foreign"`
	Removed  int             `json:"removed"`
	Added    int             `json:"added"`
	OrcaLink *FWLinkReport   `json:"orcalink,omitempty"`
	FWRefresh
	// Diagnosis describes the snapshot before counting simulated changes.
	// It is not part of the legacy command response.
	Diagnosis string   `json:"-"`
	Affected  []string `json:"-"`
}

// Quiet mirrors the scheduler's logging decision, including its deliberate
// exclusion of changes to the link and DNS observations.
func (r FWCompatReport) Quiet() bool {
	return r.Added == 0 && r.Removed == 0 && r.NetScripts == 0
}

var fwIdentifier = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

type fwKey struct{ family, table, chain string }
type fwPresence struct {
	out, back bool
	removable int
}

func (r *FWCompatReport) inspect(c FWChain, seen fwPresence, active bool) {
	if !fwIdentifier.MatchString(c.Family) || !fwIdentifier.MatchString(c.Table) || !fwIdentifier.MatchString(c.Chain) {
		return
	}
	if len(r.Affected) < 3 {
		r.Affected = append(r.Affected, c.Table+"/"+c.Chain)
	}
	if !seen.out || !seen.back {
		r.Diagnosis = "incomplete"
	} else if r.Diagnosis == "" {
		r.Diagnosis = "covered"
	}
	if !active {
		r.Removed += seen.removable
		return
	}
	n := 0
	if !seen.out && !c.FailOut {
		n++
	}
	if !seen.back && !c.FailBack {
		n++
	}
	r.Chains = append(r.Chains, FWChainReport{Table: c.Table, Chain: c.Chain, Added: n})
	r.Foreign++
	r.Added += n
}

func (m *Manager) compatCounts() (active bool, wanted int) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for id, u := range m.records {
		if u.State == "destroyed" {
			continue
		}
		active = true
		if u.Role != Comm {
			continue
		}
		if _, _, err := m.endpoints(id); err != nil {
			continue
		}
		if u.Link != nil && u.Link.Enabled {
			wanted += 3
		}
		if u.Xfer != nil && u.Xfer.Enabled {
			wanted += 3
		}
	}
	return
}

// FWCompat is the no-argument command view. The in-memory channels are
// assumed consistent with the live inventory. No changes are inferred.
func (m *Manager) FWCompat() FWCompatReport {
	r, _ := m.CheckFWCompat(FWFixture{})
	return r
}

// CheckFWCompat counts simulated outcomes. An unreadable foreign inventory
// gives no chain diagnosis. Missing and unreadable link tables are distinct.
func (m *Manager) CheckFWCompat(q FWFixture) (FWCompatReport, error) {
	active, wanted := m.compatCounts()
	x, l, f := q.Links, q.Legacy, q.Refresh
	for _, n := range []int{x.Added, x.Removed, l.Out, l.Back, f.NetScripts, f.CommControl, f.EgressGuard, f.ComputeLimits, f.ComputeUnits} {
		if n < 0 || n > 1<<20 {
			return FWCompatReport{}, ErrInvalid
		}
	}
	if x.Added > wanted || (x.Unreadable || x.MissingTable) && (x.Removed != 0 || x.Added != 0) {
		return FWCompatReport{}, ErrInvalid
	}
	r := FWCompatReport{Chains: []FWChainReport{}, FWRefresh: f}
	exists := !x.MissingTable
	link := FWLinkReport{Table: &exists, OK: !x.Failed, Wanted: wanted, Added: x.Added, Removed: x.Removed}
	if x.Unreadable {
		link = FWLinkReport{}
	} else if !exists {
		link.OK = wanted == 0
	}
	if !link.OK || link.Wanted != 0 || link.Added != 0 || link.Removed != 0 {
		r.OrcaLink = &link
	}
	if q.Unreadable {
		return r, nil
	}
	markers := make(map[fwKey]fwPresence)
	for _, v := range q.Markers {
		key := fwKey{v.Family, v.Table, v.Chain}
		p := markers[key]
		switch v.Side {
		case "out":
			p.out = true
		case "back":
			p.back = true
		default:
			continue
		}
		if !v.Unremovable {
			p.removable++
		}
		markers[key] = p
	}
	legacy := fwKey{"ip", "filter", "FORWARD"}
	for _, c := range q.Chains {
		key := fwKey{c.Family, c.Table, c.Chain}
		if c.Hook != "forward" || c.Policy != "drop" || c.Type != "filter" || c.Owned || c.Table == "wsiso" || key == legacy {
			continue
		}
		r.inspect(c, markers[key], active)
	}
	if l.Drop {
		c := FWChain{Family: legacy.family, Table: legacy.table, Chain: legacy.chain, FailOut: l.FailOut, FailBack: l.FailBack}
		r.inspect(c, fwPresence{l.Out > 0, l.Back > 0, min(5, l.Out) + min(5, l.Back)}, active)
	}
	return r, nil
}
