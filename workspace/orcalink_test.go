package workspace

import (
	"slices"
	"strings"
	"testing"
)

func observedOrca(t *testing.T, m *Manager, id, op, options string, code int) OrcaLinkResult {
	t.Helper()
	v, err := m.RunOrcaLink(id, op, []byte(`{"observe":true`+options+"}"), true)
	if (err == nil) != (code == 0) || err != nil && (err.Code != code || v.Data != nil || v.Reassert) || err == nil && (v.Data["id"] != id || v.Reassert != (op != "pair")) {
		t.Fatalf("%s %s %s: %+v %+v", id, op, options, v, err)
	}
	return v
}

func TestOrcaLinkAddAndRollback(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "甲")
	must(t, m.DisableLink(c.ID))
	must(t, m.ConnectFileLink(c.ID))
	for _, fault := range []string{"conflict", "write", "reload", "enable", "reconcile"} {
		r := observedOrca(t, m, c.ID, "add", `,"fault":"`+fault+`"`, 6)
		if r.Changed || r.Forwarder != (ForwarderState{}) || len(r.Reconciled) == 0 || r.Reconciled[len(r.Reconciled)-1].Wanted != 3 || m.OrcaLinkInvolved(w.ID) {
			t.Fatal(fault, r)
		}
	}
	r := observedOrca(t, m, c.ID, "add", `,"rules":{"failAdd":[{"channel":"orcalink","comm":"ws02","target":"ws01","port":6768,"kind":"new"}]}`, 6)
	if r.Changed || len(r.Reconciled) != 2 || r.Reconciled[0].Added != 5 || r.Reconciled[1].Removed != 2 || !r.Reconciled[1].OK {
		t.Fatal(r)
	}
	r = observedOrca(t, m, c.ID, "add", "", 0)
	if !r.Changed || r.Data["rules"] != 6 || r.Data["egress"] != true || r.Data["forwarder"] != true || !r.Forwarder.Ready(w.Port) {
		t.Fatal(r)
	}
	observedOrca(t, m, c.ID, "pair", "", 0)
	r = observedOrca(t, m, c.ID, "add", `,"rules":{"missingTable":true}`, 6)
	if r.Changed || len(r.Reconciled) != 1 || !r.Forwarder.Ready(w.Port) {
		t.Fatal(r)
	}
	must(t, m.Authorize(c.ID, w.ID))
	must(t, m.AuthorizeFiles(c.ID, w.ID))
}

func TestOrcaLinkRemovalFailures(t *testing.T) {
	for _, tc := range []struct {
		fault                       string
		code                        int
		installed, enabled, running bool
	}{
		{"stop", 6, true, true, true}, {"disable", 6, true, true, false}, {"delete", 0, true, false, false},
		{"reload", 6, false, false, false}, {"reconcile", 6, false, false, false},
	} {
		m := New()
		w := create(t, m, CreateRequest{})
		c := pair(t, m, w, "甲")
		must(t, m.ConnectFileLink(c.ID))
		r := observedOrca(t, m, c.ID, "remove", `,"fault":"`+tc.fault+`"`, tc.code)
		s := r.Forwarder
		if !r.Changed || s.Installed != tc.installed || s.Enabled != tc.enabled || s.Running != tc.running ||
			m.Authorize(c.ID, w.ID) == nil || m.OrcaLinkInvolved(w.ID) {
			t.Fatal(tc, r)
		}
		must(t, m.AuthorizeFiles(c.ID, w.ID))
		if _, e := m.NativeState(); (e != nil) != tc.installed {
			t.Fatal(tc, e)
		}
		r = observedOrca(t, m, c.ID, "remove", `,"rules":{"missingTable":true}`, 0)
		if r.Changed != tc.installed || r.Data["removed"] != 0 || r.Forwarder != (ForwarderState{}) {
			t.Fatal(tc, r)
		}
		_, e := m.NativeState()
		must(t, e)
	}
}

func TestOrcaLinkPairSamples(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "甲")
	must(t, m.DisableLink(c.ID))
	observedOrca(t, m, c.ID, "pair", "", 3)
	observedOrca(t, m, c.ID, "add", "", 0)
	for _, sample := range []string{"missing", "wrong-port", "browser-only", "recent-failed", "invocation-failed", "invocation-invalid", "current-failed", "unrelated", "split"} {
		r := observedOrca(t, m, c.ID, "pair", `,"sample":"`+sample+`"`, 6)
		if r.Changed || slices.Contains(r.Trace, "pair-write") || m.Authorize(c.ID, w.ID) == nil {
			t.Fatal(sample, r)
		}
	}
	r := observedOrca(t, m, c.ID, "pair", `,"sample":"rotated"`, 0)
	if !r.Changed || !slices.Contains(r.Trace, "pair-reload") {
		t.Fatal(r)
	}
	for _, fault := range []string{"conflict", "reload", "rejected", "noCLI", "failed"} {
		r = observedOrca(t, m, c.ID, "pair", `,"fault":"`+fault+`"`, 6)
		if r.Changed || r.Forwarder.PairUnit || !slices.Equal(r.Trace[len(r.Trace)-2:], []string{"pair-delete", "pair-reload"}) {
			t.Fatal(fault, r)
		}
		must(t, m.Authorize(c.ID, w.ID))
	}
	r = observedOrca(t, m, c.ID, "pair", `,"fault":"cleanup"`, 0)
	if !r.Changed || !r.Forwarder.PairUnit {
		t.Fatal(r)
	}
	if _, e := m.NativeState(); e == nil {
		t.Fatal("lost pending cleanup")
	}
	observedOrca(t, m, c.ID, "pair", "", 0)
	data, e := m.NativeState()
	must(t, e)
	restored, e := LoadNativeState(data)
	must(t, e)
	must(t, restored.Authorize(c.ID, w.ID))
}

func TestOrcaLinkLifecycle(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "甲")
	must(t, m.ConnectFileLink(c.ID))
	stopped, e := m.StopObserved(c.ID, []byte(`{"observeLinks":true,"forwarderFault":"stop"}`))
	if e == nil || !stopped.Changed || stopped.State != "failed" || !stopped.LinkUpdate.Forwarder.Running {
		t.Fatal(stopped, e)
	}
	_, e = m.StopObserved(c.ID, nil)
	must(t, e)
	bad, e := m.StartObserved(c.ID, []byte(`{"observeLinks":true,"forwarderFault":"start","linkInventory":{}}`))
	must(t, e)
	obs := bad.LinkUpdate
	if bad.State != "running" || !bad.Link.Paired || *obs.Active || obs.Reconciled.Added != 6 || !slices.Equal(obs.Trace, []string{"enable", "start", "reconcile"}) {
		t.Fatal(bad, obs)
	}
	if m.Authorize(c.ID, w.ID) == nil || m.Pair(c.ID) == nil {
		t.Fatal("routed through inactive service")
	}
	must(t, m.AuthorizeFiles(c.ID, w.ID))
	if _, e = m.NativeState(); e == nil {
		t.Fatal("stale grant exported")
	}
	v, e := m.StartObserved(c.ID, []byte(`{"observeLinks":true,"linkInventory":{"missingTable":true}}`))
	must(t, e)
	obs = v.LinkUpdate
	if !*obs.Active || obs.Reconciled.OK || !slices.Equal(obs.Trace, []string{"enable", "start", "reconcile", "active"}) {
		t.Fatal(obs)
	}
	must(t, m.Authorize(c.ID, w.ID))
}

func TestOrcaLinkPortReceiptAndLiveRoute(t *testing.T) {
	for _, fault := range []string{"write", "conflict", "reload", "restart"} {
		t.Run(fault, func(t *testing.T) {
			m := New()
			w := create(t, m, CreateRequest{})
			c := pair(t, m, w, "甲")
			must(t, m.ConnectFileLink(c.ID))
			moved, e := m.SetPortObserved(w.ID, 6773, []byte(`{"observeLinks":true,"forwarderFault":"`+fault+`"}`))
			must(t, e)
			l := moved.LinkUpdate
			if !slices.Equal(l.Touched, []string{c.ID}) || l.Reconciled.Added != 3 || l.Reconciled.Removed != 3 || l.Reconciled.Wanted != 6 || m.Pair(c.ID) == nil {
				t.Fatal(l)
			}
			expected := 0
			if fault == "restart" {
				expected = 3
			}
			observedOrca(t, m, c.ID, "pair", "", expected)
			rec, _ := m.Get(c.ID)
			if rec.Link.Paired != (expected == 0) || m.Authorize(c.ID, w.ID) == nil {
				t.Fatal(rec)
			}
			if _, e = m.NativeState(); e == nil {
				t.Fatal("exported stale port")
			}
			must(t, m.AuthorizeFiles(c.ID, w.ID))
			must(t, m.Stop(c.ID))
			must(t, m.Start(c.ID))
			must(t, m.Pair(c.ID))
			must(t, m.Authorize(c.ID, w.ID))
			s, _ := m.Forwarder(c.ID)
			if !s.Ready(6773) {
				t.Fatal(s)
			}
		})
	}
}

func TestOrcaLinkRejectInput(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "甲")
	for _, raw := range []string{`null`, `{}`, `{"observe":true,"observe":false}`, `{"observe":true,"sample":"ok"}`, `{"observe":true,"rules":null}`, `{"observe":true,"target":"ws02"}`, `{"observe":true,"rules":{"current":[{}]}}`, `{"observe":true,"rules":{},"fault":"reconcile"}`, `{"observe":true,"fault":"unknown"}`, strings.Repeat(" ", 66<<10) + `{"observe":true}`} {
		r, err := m.RunOrcaLink(c.ID, "remove", []byte(raw), false)
		if r.Changed || err == nil || err.Code != 2 {
			t.Fatal("accepted malformed request")
		}
		must(t, m.Authorize(c.ID, w.ID))
	}
	observedOrca(t, m, w.ID, "remove", "", 3)
	observedOrca(t, m, "ws08", "add", "", 7)
	observedOrca(t, m, c.ID, "pair", `,"rules":{}`, 2)
	observedOrca(t, m, c.ID, "pair", `,"sample":"external"`, 2)
	observedOrca(t, m, c.ID, "pair", `,"sample":"ok","fault":"noOffer"`, 2)
	if _, e := m.SetPortObserved(w.ID, 6773, []byte(`{"forwarderFault":"other"}`)); e == nil {
		t.Fatal("invalid port fault")
	}
	if _, e := m.StartObserved(c.ID, []byte(`{"observeLinks":true,"linkInventory":{"missingTable":true,"current":[{}]}}`)); e == nil {
		t.Fatal("invalid inventory")
	}
	must(t, m.Authorize(c.ID, w.ID))
}
