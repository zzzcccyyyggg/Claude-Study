package workspace

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

func TestHostCompatInventory(t *testing.T) {
	m := New()
	b, err := json.Marshal(m.FWCompat())
	if err != nil || string(b) != `{"chains":[],"foreign":0,"removed":0,"added":0}` {
		t.Fatal(string(b), err)
	}
	w, err := m.Create(CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.Create(CreateRequest{Role: Comm, Target: w.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err = m.EnableLink(c.ID); err != nil {
		t.Fatal(err)
	}
	if err = m.SetFileLink(c.ID, Xfer{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	records := m.List()
	r := m.FWCompat()
	if r.OrcaLink == nil || r.OrcaLink.Wanted != 6 || !r.OrcaLink.OK || !r.Quiet() {
		t.Fatal(r)
	}
	if !reflect.DeepEqual(records, m.List()) {
		t.Fatal("inspection changed inventory")
	}
	for _, tc := range []struct {
		input   FWLinkObservation
		want    int
		unknown bool
	}{
		{FWLinkObservation{Unreadable: true}, 0, true}, {FWLinkObservation{MissingTable: true}, 6, false},
		{FWLinkObservation{Failed: true, Added: 1, Removed: 2}, 6, false},
	} {
		v, e := m.CheckFWCompat(FWFixture{Links: tc.input})
		if e != nil || v.OrcaLink == nil || v.OrcaLink.OK || (v.OrcaLink.Table == nil) != tc.unknown || v.OrcaLink.Wanted != tc.want {
			t.Fatal(v, e)
		}
	}
	if err = m.DisableLink(c.ID); err != nil || m.FWCompat().OrcaLink.Wanted != 3 {
		t.Fatal(err)
	}
	if err = m.Destroy(w.ID, true); err != nil || m.FWCompat().OrcaLink != nil {
		t.Fatal(err)
	}
}

func TestHostCompatObservations(t *testing.T) {
	q := FWFixture{Legacy: FWLegacy{Drop: true, Out: 9, Back: 1}}
	for _, label := range []string{"a", "b", "c", "d", "bad label", "wsiso"} {
		q.Chains = append(q.Chains, FWChain{Family: "lab", Table: label, Chain: "test", Hook: "forward", Policy: "drop", Type: "filter"})
		q.Markers = append(q.Markers, FWMarker{Family: "lab", Table: label, Chain: "test", Side: "out"})
		if label != "d" {
			q.Markers = append(q.Markers, FWMarker{Family: "lab", Table: label, Chain: "test", Side: "back", Unremovable: true})
		}
	}
	q.Markers = append(q.Markers, FWMarker{Family: "other", Table: "d", Chain: "test", Side: "back"}, q.Markers[0])
	m := New()
	r, err := m.CheckFWCompat(q)
	if err != nil || r.Foreign != 0 || r.Removed != 11 || r.Diagnosis != "incomplete" || len(r.Affected) != 3 || r.Quiet() {
		t.Fatal(r, err)
	}
	if _, err = m.Create(CreateRequest{}); err != nil {
		t.Fatal(err)
	}
	r, err = m.CheckFWCompat(q)
	if err != nil || r.Foreign != 5 || r.Added != 1 || r.Removed != 0 || r.Chains[3].Added != 1 {
		t.Fatal(r, err)
	}
	q.Chains[3].FailBack = true
	r, err = m.CheckFWCompat(q)
	if err != nil || r.Added != 0 || !r.Quiet() || r.Diagnosis != "incomplete" {
		t.Fatal(r, err)
	}
	q.Chains = q.Chains[:3]
	r, err = m.CheckFWCompat(q)
	if err != nil || r.Diagnosis != "covered" {
		t.Fatal(r, err)
	}
	q.Unreadable = true
	q.Refresh = FWRefresh{DNSFile: true, CommControl: 1}
	r, err = m.CheckFWCompat(q)
	if err != nil || r.Foreign != 0 || r.Diagnosis != "" || !r.Quiet() {
		t.Fatal(r, err)
	}
	q.Refresh.NetScripts = 1
	if r, err = m.CheckFWCompat(q); err != nil || r.Quiet() {
		t.Fatal(r, err)
	}
	q.Refresh.NetScripts = -1
	if _, err = m.CheckFWCompat(q); err != ErrInvalid {
		t.Fatal(err)
	}
}

func TestHostDNSCheck(t *testing.T) {
	hosts := []string{"# ignored\rnameserver lab-public4-1 extra\nnameserver lab-private4",
		"nameserver lab-public4-1\nnameserver lab-public4-2;comment\nnameserver lab-public4-3"}
	current := "nameserver lab-public4-old # stale\nnameserver lab-public4-old"
	r := CheckDNS(hosts, &current)
	if !r.Valid || !slices.Equal(r.Desired, []string{"lab-public4-1", "lab-public4-2", "lab-public4-default-a"}) ||
		len(r.Host) != 3 || len(r.Effective) != 2 || r.Effective[1] != "lab-public4-old" {
		t.Fatal(r)
	}
	r.Current[0] = "mutated"
	if r.Effective[0] == r.Current[0] {
		t.Fatal("aliased observations")
	}
	if r = CheckDNS(nil, nil); r.Reason != "missing" || len(r.Effective) != 2 {
		t.Fatal(r)
	}
	for text, reason := range map[string]string{"# ignored": "count", "nameserver lab-public4 extra": "format", "nameserver lab-multicast4": "scope", "nameserver lab-public6": "scope", current + "\n" + current: "count"} {
		if r = CheckDNS(nil, &text); r.Valid || r.Reason != reason || len(r.Current) != 0 || len(r.Effective) != 2 {
			t.Fatal(r)
		}
	}
}

func TestHostProxyCheck(t *testing.T) {
	input := []ProxySample{
		{Label: "lab-profile.sh", Regular: true, Profile: true, Text: "ftp_proxy=[lab-loop6]"},
		{Label: "lab-user", Regular: true, Text: " Export HTTPS_PROXY = 'LAB-PRIVATE4.'; note"},
		{Label: "lab-owned.sh", Regular: true, Profile: true, Managed: true, Text: "all_proxy=lab-shared4"},
		{Label: "lab-missing", Text: "rsync_proxy=lab-link4"},
		{Label: "lab-ignored", Regular: true, Text: "all_proxy=$var\nftp_proxy=lab-public4\n# all_proxy=lab-private4"},
		{Label: "other", Regular: true, Text: "all_proxy=lab-loop4"},
	}
	if got := CheckHostProxy(input); !slices.Equal(got.Files, []string{"lab-user", "lab-profile.sh"}) {
		t.Fatal(got)
	}
	for _, value := range []string{"lab-shared4", "lab-zero6", "lab-link4", "lab-loop4", "lab-zero4", "lab.localhost."} {
		if !proxyUnreachable(value) {
			t.Fatal(value)
		}
	}
	if r := CheckHostProxy(slices.Repeat(input, 4)); len(r.Files) != 5 {
		t.Fatal(r)
	}
}
