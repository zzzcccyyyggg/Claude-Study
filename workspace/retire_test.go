package workspace

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestRetireObservedFailureAndAssociations(t *testing.T) {
	m := NewWithLimits(Limits{MaxShared: 2})
	a := create(t, m, CreateRequest{})
	b := create(t, m, CreateRequest{})
	left, right := pair(t, m, a, "甲"), pair(t, m, b, "乙")
	for _, v := range []struct{ w, c Record }{{a, left}, {b, right}} {
		must(t, m.SetFileLink(v.c.ID, Xfer{Enabled: true}))
		must(t, m.SetFileLink(v.c.ID, Xfer{Enabled: true, Keyed: true}))
		must(t, m.SetStations(v.w.ID, "single", []Station{{Slot: 1, Online: true}}))
	}
	out, e := m.DestroyObserved(a.ID, false, []byte(`{"failStep":"删除网络"}`))
	lifecycleErr(t, e, 6, "删除网络")
	if !out.Changed || !out.ChannelsRetired || out.State != "failed" || out.Deleted {
		t.Fatal(out)
	}
	c, _ := m.Get(left.ID)
	if c.Link.Enabled || c.Link.Paired || c.Xfer.Enabled || c.Xfer.Keyed {
		t.Fatal("retained authorization")
	}
	_, stations, e := m.StationInventory(a.ID)
	must(t, e)
	if len(stations) != 0 {
		t.Fatal(stations)
	}
	must(t, m.AuthorizeFiles(right.ID, b.ID))
	_, e = m.RouteStation(right.ID, b.ID, 1)
	must(t, e)
	out, e = m.DestroyObserved(a.ID, false, nil)
	must(t, e)
	if !out.Deleted || out.HomeKept || out.Leftovers == nil {
		t.Fatal(out)
	}
	next := create(t, m, CreateRequest{})
	if a.ID != next.ID || m.ValidTarget(left.ID) || m.EnableLink(left.ID) == nil {
		t.Fatal("reused association")
	}
	out, e = m.DestroyObserved(right.ID, false, nil)
	must(t, e)
	_, stations, e = m.StationInventory(b.ID)
	must(t, e)
	if len(stations) != 1 || !out.Deleted {
		t.Fatal("unrelated station removed")
	}
}

func TestRetireObservedRetainedHome(t *testing.T) {
	m := New()
	u := create(t, m, CreateRequest{RequireMihomo: true})
	_, e := m.SetLocaleJSON(u.ID, []byte(`{"timezone":"UTC"}`))
	must(t, e)
	_, e = m.FileGrantChange(u.ID, false, []byte(`{"fixture":1}`))
	must(t, e)
	out, e := m.DestroyObserved(u.ID, true, []byte(`{"failStep":"删除用户","leftovers":["home","files","owner","desktop"]}`))
	must(t, e)
	if !out.Changed || out.Deleted || !out.HomeKept || !slices.Equal(out.Leftovers, []string{"files", "desktop"}) {
		t.Fatal(out)
	}
	r, _ := m.Get(u.ID)
	v, _ := m.LocaleStatus(u.ID)
	if r.EgressPending || v.Identity.Configured || len(m.records[u.ID].operatorGrants) > 0 {
		t.Fatal(r, v)
	}
	before := m.History(u.ID)
	out, e = m.DestroyObserved(u.ID, true, nil)
	must(t, e)
	raw, _ := json.Marshal(out)
	if out.Changed || strings.Contains(string(raw), "leftovers") || !slices.Equal(before, m.History(u.ID)) {
		t.Fatal(out)
	}
	if create(t, m, CreateRequest{}).ID == u.ID {
		t.Fatal("released retained ID")
	}
	out, e = m.DestroyObserved(u.ID, false, []byte(`{"failStep":"删除网络"}`))
	must(t, e)
	raw, _ = json.Marshal(out)
	if out.ChannelsRetired || !out.Deleted || !strings.Contains(string(raw), `"leftovers":[]`) {
		t.Fatal(out)
	}
}

func TestRetireObservedFinalDeleteRetry(t *testing.T) {
	m := New()
	id := create(t, m, CreateRequest{User: "example"}).ID
	before := m.History(id)
	for _, raw := range []string{`{"leftovers":["unexpected"]}`, `{"leftovers":["files","files"]}`, `{"failStep":"other"}`, `{"unitsMissing":0}`} {
		v, e := m.DestroyObserved(id, false, []byte(raw))
		lifecycleErr(t, e, 2, "参数校验")
		if v.Changed || !slices.Equal(before, m.History(id)) {
			t.Fatal(v)
		}
	}
	_, e := m.DestroyObserved(id, true, []byte(`{"unitsMissing":true,"failStep":"停用单元"}`))
	must(t, e)
	v, e := m.DestroyObserved(id, false, []byte(`{"owner":"foreign"}`))
	lifecycleErr(t, e, 6, "删除用户")
	if v.ChannelsRetired || !v.Changed || !v.HomeKept || v.State != "failed" {
		t.Fatal(v)
	}
	v, e = m.DestroyObserved(id, false, nil)
	must(t, e)
	if !v.Deleted || !v.ChannelsRetired {
		t.Fatal(v)
	}
}
