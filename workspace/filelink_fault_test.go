package workspace

import (
	"reflect"
	"strings"
	"testing"
)

func TestFileLinkFaultState(t *testing.T) {
	m := NewWithLimits(Limits{MaxShared: 2})
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "主控")
	other := pair(t, m, w, "乙方")
	ready := Xfer{Enabled: true, Keyed: true}
	must(t, m.EnableFileLink(other.ID))
	must(t, m.SetFileLink(other.ID, ready))
	fail := func(op, fault string, code int, change bool, want Xfer) {
		t.Helper()
		before := m.List()
		changed, err := m.ObserveFileLinkFailure(c.ID, op, []byte(`{"fault":"`+fault+`"}`))
		if changed != change || err == nil || err.Code != code || err.Step != "文件互传通道" {
			t.Fatalf("%s %s: %v %v", op, fault, changed, err)
		}
		if change == reflect.DeepEqual(before, m.List()) {
			t.Fatal("incorrect change observation")
		}
		got, _ := m.Get(c.ID)
		peer, _ := m.Get(other.ID)
		if *got.Xfer != want || *peer.Xfer != ready || !got.Link.Paired || !peer.Link.Paired {
			t.Fatal(got, peer)
		}
	}
	fail("add", "reconcile", 6, false, Xfer{})
	must(t, m.EnableFileLink(c.ID))
	fail("add", "reconcile", 6, false, Xfer{Enabled: true})
	must(t, m.SetFileLink(c.ID, ready))
	fail("add", "reconcile", 6, false, ready)
	must(t, m.AuthorizeFiles(c.ID, w.ID))
	must(t, m.Stop(w.ID))
	fail("add", "reconcile", 6, false, ready)
	fail("remove", "cleanup", 6, true, Xfer{})
	must(t, m.Start(w.ID))
	if m.AuthorizeFiles(c.ID, w.ID) == nil {
		t.Fatal("revocation lost after restart")
	}
	must(t, m.AuthorizeFiles(other.ID, w.ID))
	must(t, m.Authorize(c.ID, w.ID))
	must(t, m.EnableFileLink(c.ID))
	must(t, m.SetFileLink(c.ID, ready))
	must(t, m.SetComponent(w.ID, "files", false))
	fail("add", "reconcile", 3, false, ready)
	fail("remove", "reconcile", 6, true, Xfer{})
	must(t, m.SetComponent(w.ID, "files", true))
	if m.AuthorizeFiles(c.ID, w.ID) == nil {
		t.Fatal("component reactivated access")
	}
	must(t, m.AuthorizeFiles(other.ID, w.ID))
	fail("remove", "cleanup", 6, false, Xfer{})
}

func TestFileLinkFaultValidation(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "主控")
	must(t, m.EnableFileLink(c.ID))
	must(t, m.SetFileLink(c.ID, Xfer{Enabled: true, Keyed: true}))
	before := m.List()
	reject := func(id, op, raw string, code int) {
		t.Helper()
		changed, err := m.ObserveFileLinkFailure(id, op, []byte(raw))
		if changed || err == nil || err.Code != code || !reflect.DeepEqual(before, m.List()) {
			t.Fatalf("accepted %q %s %s", raw, op, id)
		}
	}
	const failed = `{"fault":"reconcile"}`
	for _, raw := range []string{"", "null", "[]", "{}", `{"fault":null}`, `{"fault":false}`, `{"Fault":"cleanup"}`,
		`{"fault":"cleanup","fault":"reconcile"}`, `{"fault":"cleanup","target":"ws02"}`,
		`{"fault":"other"}`, `{"fault":"cleanup"}{}`, strings.Repeat(" ", 513) + failed, string([]byte{0xff})} {
		reject(c.ID, "remove", raw, 2)
	}
	reject(c.ID, "key", failed, 2)
	reject(c.ID, "add", `{"fault":"cleanup"}`, 2)
	reject(c.ID, "other", failed, 2)
	reject(w.ID, "remove", failed, 3)
	reject("ws08", "remove", failed, 7)
	must(t, m.Destroy(w.ID, false))
	if newWork := create(t, m, CreateRequest{}); newWork.ID != w.ID {
		t.Fatal("expected reused work ID")
	}
	before = m.List()
	reject(c.ID, "add", failed, 3)
}
