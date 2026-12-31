package workspace

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func reconcileFixture(t *testing.T, link, files bool) (*Manager, Record, Record) {
	t.Helper()
	m := New()
	work, e := m.Create(CreateRequest{})
	must(t, e)
	comm, e := m.Create(CreateRequest{Role: Comm, Target: work.ID})
	must(t, e)
	if link {
		must(t, m.EnableLink(comm.ID))
	}
	if files {
		must(t, m.EnableFileLink(comm.ID))
	}
	return m, work, comm
}

func reconcileStep(t *testing.T, m *Manager, q LinkReconcileInput, ok bool, wanted, added, removed int) LinkReconcileInput {
	t.Helper()
	before := m.List()
	current, fails := slices.Clone(q.Current), slices.Clone(q.FailAdd)
	got, e := m.ReconcileLinks(q)
	must(t, e)
	if got.Table == nil || !*got.Table || got.OK != ok || got.Wanted != wanted || got.Added != added || got.Removed != removed {
		t.Fatal(got)
	}
	m.mu.RLock()
	second, next, err := m.reconcileLinkState(q)
	m.mu.RUnlock()
	must(t, err)
	if !reflect.DeepEqual(got, second) || !reflect.DeepEqual(before, m.List()) || !slices.Equal(q.Current, current) || !slices.Equal(q.FailAdd, fails) {
		t.Fatal("observation changed state or disagreed with the public view")
	}
	return next
}

func TestLinkReconcilePairs(t *testing.T) {
	m, w, c := reconcileFixture(t, true, true)
	second, e := m.Create(CreateRequest{Role: Comm, Target: w.ID})
	must(t, e)
	must(t, m.EnableLink(second.ID))
	all := m.WantedLinkRules()
	if len(all) != 9 {
		t.Fatal(all)
	}
	for i, id := range []string{c.ID, second.ID, c.ID} {
		channel, port := "orcalink", w.Port
		if i == 2 {
			channel, port = "filelink", 2222
		}
		for j, kind := range []string{"new", "est-out", "est-back"} {
			expected := LinkRule{Channel: channel, Comm: id, Target: w.ID, Port: port, Kind: kind}
			if all[i*3+j] != expected {
				t.Fatalf("item %d: %#v", i*3+j, all)
			}
		}
	}
	if m.Authorize(c.ID, w.ID) == nil || m.AuthorizeFiles(c.ID, w.ID) == nil {
		t.Fatal("observation gave permission")
	}
	clear(all)
	q := reconcileStep(t, m, LinkReconcileInput{}, true, 9, 9, 0)
	if q.Current[0].Kind != "est-back" || q.Current[0].Channel != "filelink" {
		t.Fatal(q)
	}
	m.SetFeatures(Features{})
	reconcileStep(t, m, q, true, 9, 0, 0)
}

func TestLinkReconcileInvolved(t *testing.T) {
	m, w, c := reconcileFixture(t, true, false)
	if m.FileLinkInvolved(w.ID) || m.FileLinkInvolved(c.ID) {
		t.Fatal("communication link alone")
	}
	must(t, m.EnableFileLink(c.ID))
	if !m.FileLinkInvolved(w.ID) || !m.FileLinkInvolved(c.ID) || m.FileLinkInvolved("") || m.FileLinkInvolved("ws08") {
		t.Fatal("involved endpoints")
	}
	// Cleanup still sees the enabled record. The desired set additionally
	// requires an existing target with the originally assigned identity.
	m.records[w.ID].State = "destroying"
	if len(m.WantedLinkRules()) != 6 {
		t.Fatal("destroying is not yet destroyed")
	}
	m.records[w.ID].State = "destroyed"
	if len(m.WantedLinkRules()) != 0 || !m.FileLinkInvolved(w.ID) {
		t.Fatal("destroyed target")
	}
	m.records[w.ID].State = "stopped"
	m.records[w.ID].generation++
	if len(m.WantedLinkRules()) != 0 {
		t.Fatal("reassigned target")
	}
	m.records[w.ID].generation--
	m.records[w.ID].Role = Comm
	if len(m.WantedLinkRules()) != 0 {
		t.Fatal("wrong target role")
	}
	m.records[w.ID].Role = Work
	m.records[c.ID].State = "destroyed"
	if len(m.WantedLinkRules()) != 0 || !m.FileLinkInvolved(c.ID) {
		t.Fatal("destroyed owner")
	}
	m.records[c.ID].State = "stopped"
	delete(m.records, w.ID)
	if len(m.WantedLinkRules()) != 0 || !m.FileLinkInvolved(w.ID) {
		t.Fatal("missing target")
	}
	must(t, m.SetFileLink(c.ID, Xfer{}))
	if m.FileLinkInvolved(c.ID) || m.FileLinkInvolved(w.ID) {
		t.Fatal("revoked file link")
	}
}

func TestLinkReconcilePortAndRevocation(t *testing.T) {
	m, w, c := reconcileFixture(t, true, true)
	q := LinkReconcileInput{Current: m.WantedLinkRules()}
	must(t, m.SetPort(w.ID, 6775))
	q = reconcileStep(t, m, q, true, 6, 3, 3)
	for _, r := range q.Current {
		if r.Channel == "filelink" && r.Port != 2222 || r.Channel == "orcalink" && r.Port != 6775 {
			t.Fatal(r)
		}
	}
	must(t, m.DisableLink(c.ID))
	q = reconcileStep(t, m, q, true, 3, 0, 3)
	if !m.FileLinkInvolved(w.ID) {
		t.Fatal("independent file link dropped")
	}
	must(t, m.SetFileLink(c.ID, Xfer{}))
	q = reconcileStep(t, m, q, true, 0, 0, 3)
	reconcileStep(t, m, q, true, 0, 0, 0)
}

func TestLinkReconcileDuplicateAndStale(t *testing.T) {
	m, _, _ := reconcileFixture(t, true, false)
	rules := m.WantedLinkRules()
	blocked := rules[0]
	blocked.Unremovable = true
	stale := rules[2]
	stale.Comm = "ws03"
	q := LinkReconcileInput{Current: []LinkRule{blocked, stale, rules[0], stale, rules[2]}, FailAdd: []LinkRule{rules[0], stale}}
	next := reconcileStep(t, m, q, true, 3, 1, 3)
	if !slices.Equal(next.Current, []LinkRule{rules[1], blocked, rules[2]}) {
		t.Fatal(next)
	}
	// A blocked first copy can stay. A blocked extra copy cannot be removed.
	stale.Unremovable = true
	q.Current = []LinkRule{rules[0], blocked, stale}
	q.FailAdd = []LinkRule{rules[1]}
	next = reconcileStep(t, m, q, false, 3, 1, 0)
	if !slices.Equal(next.Current, []LinkRule{rules[2], rules[0], blocked, stale}) {
		t.Fatal(next)
	}
	next.Current[1].Kind = "est-back"
	next.FailAdd[0].Kind = "new"
	if q.Current[0] != rules[0] || q.FailAdd[0] != rules[1] {
		t.Fatal("fixture slices aliased")
	}
}

func TestLinkReconcileRollback(t *testing.T) {
	m, _, c := reconcileFixture(t, true, false)
	previous := m.WantedLinkRules()
	must(t, m.EnableFileLink(c.ID))
	fileRule := m.WantedLinkRules()[4]
	fileRule.Port = 0
	after := reconcileStep(t, m, LinkReconcileInput{Current: previous, FailAdd: []LinkRule{fileRule}}, false, 6, 2, 0)
	must(t, m.SetFileLink(c.ID, Xfer{}))
	rollback := reconcileStep(t, m, after, true, 3, 0, 2)
	if !slices.Equal(rollback.Current, previous) {
		t.Fatal(rollback)
	}
}

func TestLinkReconcileTables(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		m, _, _ := reconcileFixture(t, false, enabled)
		missing, e := m.ReconcileLinks(LinkReconcileInput{MissingTable: true})
		if e != nil || missing.Table == nil || *missing.Table || missing.OK == enabled ||
			missing.Wanted != len(m.WantedLinkRules()) || missing.Added != 0 || missing.Removed != 0 {
			t.Fatal(missing, e)
		}
		unknown, e := m.ReconcileLinks(LinkReconcileInput{Unreadable: true})
		if e != nil || unknown != (FWLinkReport{}) {
			t.Fatal(unknown, e)
		}
	}
}

func TestLinkReconcileJSON(t *testing.T) {
	const rule = `{"comm":"ws02","target":"ws01","kind":"new","channel":"filelink"}`
	raw := `{"current":[` + rule + `,` + rule + `],"failAdd":[{"channel":"orcalink","comm":"ws03","target":"ws04","port":9775,"kind":"est-back"}]}`
	q, e := ParseLinkReconcileInput([]byte(raw))
	if e != nil || len(q.Current) != 2 || q.Current[0].Port != 2222 || q.Current[0] != q.Current[1] || len(q.FailAdd) != 1 {
		t.Fatal(q, e)
	}
	for _, src := range []string{`{}`, `{"current":[]}`, `{"missingTable":true}`, `{"unreadable":true}`} {
		q, err := ParseLinkReconcileInput([]byte(src))
		b, e := json.Marshal(q)
		if err != nil || e != nil || string(b) != src {
			t.Fatal(src, q, err, e, string(b))
		}
	}
	for _, src := range []string{"", `null`, `[]`, `{}[]`, `{"Current":[]}`, `{"unknown":0}`,
		`{"current":[],"\u0063urrent":[]}`, `{"unreadable":null}`, `{"unreadable":1}`, `{"current":null}`,
		`{"missingTable":true,"unreadable":true}`, `{"missingTable":true,"current":[` + rule + `]}`,
		`{"unreadable":true,"failAdd":[` + rule + `]}`, `{"failAdd":[` + rule + `,` + rule + `]}`,
		`{"failAdd":[` + rule[:len(rule)-1] + `,"unremovable":false}]}`,
		`{"current":[null]}`, `{"current":[[]]}`, `{"current":[{}]}`, `{"current":{}}`,
		`{}` + strings.Repeat(" ", maxLinkInput-1), "{\xff}",
	} {
		if _, e := ParseLinkReconcileInput([]byte(src)); e != ErrInvalid {
			t.Fatalf("accepted %.100s", src)
		}
	}
	for _, bad := range []string{
		strings.Replace(rule, `"comm"`, `"Comm"`, 1), strings.Replace(rule, "ws02", "ws00", 1), strings.Replace(rule, "ws02", "ws01", 1),
		strings.Replace(rule, "ws01", "ws09", 1), strings.Replace(rule, "filelink", "foreign", 1), strings.Replace(rule, "filelink", "orcalink", 1),
		strings.Replace(rule, "new", "est", 1), strings.Replace(rule, `"kind"`, `"kind":"new","\u006bind"`, 1),
		rule[:len(rule)-1] + `,"port":65536}`, rule[:len(rule)-1] + `,"port":0}`, rule[:len(rule)-1] + `,"port":1.0}`,
		rule[:len(rule)-1] + `,"port":null}`, rule[:len(rule)-1] + `,"unremovable":null}`, rule[:len(rule)-1] + `,"extra":1}`,
	} {
		if _, e := ParseLinkReconcileInput([]byte(`{"current":[` + bad + `]}`)); e != ErrInvalid {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestLinkReconcileLimits(t *testing.T) {
	m, _, c := reconcileFixture(t, false, true)
	file := m.WantedLinkRules()[0]
	stale := file
	stale.Comm = "ws08"
	stale.Unremovable = true
	rows := slices.Repeat([]LinkRule{stale}, maxLinkCurrent)
	q := LinkReconcileInput{Current: rows, FailAdd: []LinkRule{file}}
	next := reconcileStep(t, m, q, false, 3, 2, 0)
	if len(next.Current) != maxLinkCurrent+2 {
		t.Fatal(len(next.Current))
	}
	if _, err := m.ReconcileLinks(next); err != ErrInvalid {
		t.Fatal(err)
	}
	must(t, m.SetFileLink(c.ID, Xfer{}))
	m.mu.RLock()
	rollback, left, err := m.reconcileLinkState(next)
	m.mu.RUnlock()
	if err != nil || rollback.OK || rollback.Removed != 2 || !slices.Equal(left.Current, rows) {
		t.Fatal(rollback, err)
	}
	for _, bad := range []LinkReconcileInput{
		next, {FailAdd: []LinkRule{stale}}, {FailAdd: slices.Repeat([]LinkRule{file}, maxLinkFailAdd+1)},
		{FailAdd: []LinkRule{file, file}}, {Current: []LinkRule{{}}}, {Unreadable: true, MissingTable: true},
	} {
		if _, e := m.ReconcileLinks(bad); e != ErrInvalid {
			t.Fatal(e)
		}
		b, e := json.Marshal(bad)
		must(t, e)
		if _, e := ParseLinkReconcileInput(b); e != ErrInvalid {
			t.Fatal("accepted invalid request")
		}
	}
}
