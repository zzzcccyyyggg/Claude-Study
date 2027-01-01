package workspace

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestGroupNicknameRoutingView(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "")
	people := []Contact{{Name: "@主控"}}
	groups := []Group{{Name: "＠项目组", Self: "@＠助手", Members: []string{"@张三", "＠李四", "助手"}, Agent: "codex"}}
	must(t, m.SetContacts(c.ID, people, groups))
	before, err := m.ControlJSON(c.ID)
	must(t, err)
	view := m.ChatRoutes(false)
	record, ok := view.Get(c.ID)
	if !ok || record.Groups[0].Self != "助手" || record.Groups[0].Members[0] != "张三" || record.Contacts[0].Name != "@主控" {
		t.Fatal("wrong routing view")
	}
	record.Groups[0].Members[0] = "陌生人"
	for _, tc := range []struct {
		chat, sender string
		allowed      bool
	}{
		{"@主控", "", true}, {"主控", "", false}, {"@主控", "张三", false},
		{"＠项目组", "张三", true}, {"＠项目组", "李四", true}, {"项目组", "张三", false},
		{"＠项目组", "@张三", false}, {"＠项目组", "＠李四", false}, {"＠项目组", "助手", false},
		{"＠项目组", "陌生人", false},
	} {
		r, err := m.Resolve(c.ID, tc.chat, tc.sender)
		if (err == nil) != tc.allowed || m.StoredPeer(c.ID, w.ID, tc.chat, tc.sender) != tc.allowed ||
			tc.allowed && (r.WorkID != w.ID || r.CommID != c.ID) {
			t.Fatal(tc, r, err)
		}
	}
	old := m.ChatRoutes(true)
	if !old.StoredPeer(c.ID, w.ID, "＠项目组", "@张三") || old.StoredPeer(c.ID, w.ID, "＠项目组", "张三") {
		t.Fatal("old queue owner reinterpreted")
	}
	after, err := m.ControlJSON(c.ID)
	if err != nil || !bytes.Equal(before, after) || !bytes.Contains(after, []byte("@＠助手")) || !bytes.Contains(after, []byte("＠李四")) {
		t.Fatal("management spelling changed", string(after))
	}
	for _, names := range [][]string{{"张三", "@张三"}, {"＠A", "a"}, {"张三", "@"}} {
		groups[0].Members = names
		must(t, m.SetContacts(c.ID, people, groups))
		if _, err := m.Resolve(c.ID, "＠项目组", "张三"); err == nil || m.StoredPeer(c.ID, w.ID, "＠项目组", "a") ||
			!m.StoredPeer(c.ID, w.ID, "@主控", "") {
			t.Fatal("bad group altered another grant", names)
		}
	}
}

func TestRouteIsolationAndWithdrawal(t *testing.T) {
	m := NewWithLimits(Limits{MaxShared: 2})
	left := create(t, m, CreateRequest{User: "alpha-user"})
	right := create(t, m, CreateRequest{User: "beta-user"})
	// A contact is allowed to look like another workspace identifier.
	a := pair(t, m, left, right.ID)
	b := pair(t, m, right, right.ID)
	for _, v := range []struct{ c, w, other Record }{{a, left, right}, {b, right, left}} {
		r, e := m.Resolve(v.c.ID, right.ID, "")
		if e != nil || r.CommID != v.c.ID || r.WorkID != v.w.ID || r.Agent != "claude" {
			t.Fatal(r, e)
		}
		if m.Authorize(v.c.ID, v.other.ID) == nil || m.Authorize(v.w.ID, v.c.ID) == nil || m.Authorize(v.c.ID, v.w.User) == nil {
			t.Fatal("lateral access")
		}
		if _, e := m.Create(CreateRequest{Role: Comm, Target: v.c.ID}); e == nil {
			t.Fatal("comm chain")
		}
	}
	if _, e := m.Resolve(a.ID, left.ID, ""); e == nil {
		t.Fatal("owner ID accepted in place of a contact")
	}
	must(t, m.Stop(left.ID))
	if m.Authorize(a.ID, left.ID) == nil || m.Pair(a.ID) == nil {
		t.Fatal("inactive target")
	}
	must(t, m.Authorize(b.ID, right.ID))
	must(t, m.Start(left.ID))
	must(t, m.Authorize(a.ID, left.ID))
	if m.SetPort(left.ID, right.Port) == nil {
		t.Fatal("occupied port")
	}
	must(t, m.SetPort(left.ID, 6775))
	r, _ := m.Get(a.ID)
	if r.Link.Paired || !r.Link.Enabled || m.Authorize(a.ID, left.ID) == nil {
		t.Fatal(r)
	}
	must(t, m.Pair(a.ID))
	must(t, m.DisableLink(a.ID))
	if m.Pair(a.ID) == nil || m.Authorize(a.ID, left.ID) == nil {
		t.Fatal("revoked link revived")
	}
	must(t, m.EnableLink(a.ID))
	if m.Authorize(a.ID, left.ID) == nil {
		t.Fatal("unpaired link")
	}
	must(t, m.Pair(a.ID))
	must(t, m.Destroy(left.ID, false))
	replacement := create(t, m, CreateRequest{})
	must(t, m.Start(replacement.ID))
	if replacement.ID != left.ID || m.EnableLink(a.ID) == nil || m.Authorize(a.ID, replacement.ID) == nil {
		t.Fatal("recycled ID inherited a grant")
	}
	must(t, m.Authorize(b.ID, right.ID))
}

func TestRosterControlAndAgentSelection(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "")
	people := []Contact{{Name: "主控"}, {Name: "Test", Agent: "codex", Model: "offline.1", Effort: "ultra"}}
	groups := []Group{{Name: "协作群", Agent: "codex", Self: "助手", Members: []string{"组员甲", "组员乙", "助手"}}}
	must(t, m.SetContacts(c.ID, people, groups))
	groups[0].Members[0] = "访客"
	people[0].Name = "访客"
	view, _ := m.Get(c.ID)
	view.Groups[0].Members[0] = "访客"
	view.Contacts[0].Name = "访客"
	view.Components["wxbridge"] = false
	view.Link.Enabled = false
	if r, e := m.Resolve(c.ID, "test", ""); e != nil || r.Agent != "codex" || r.Model != "offline.1" || r.Effort != "ultra" {
		t.Fatal(r, e)
	}
	if r, e := m.Resolve(c.ID, "协作群", "组员甲"); e != nil || r.WorkID != w.ID || r.Agent != "codex" {
		t.Fatal(r, e)
	}
	for _, q := range [][2]string{{"协作群", "访客"}, {"协作群", "助手"}, {"协作群", ""}, {"主控", "组员乙"}, {"访客", ""}, {"主控", "主控"}} {
		if _, e := m.Resolve(c.ID, q[0], q[1]); e == nil {
			t.Fatal(q)
		}
	}
	data, e := m.ControlJSON(c.ID)
	must(t, e)
	var body struct {
		Contacts []Contact
		Groups   []Group
		Private  *bool
		Group    *bool
	}
	if json.Unmarshal(data, &body) != nil || len(body.Contacts) != 2 || len(body.Groups) != 1 || body.Group != nil || body.Private != nil || body.Contacts[0].Name != "主控" || body.Contacts[0].Agent != "claude" || strings.Contains(string(data), w.ID) {
		t.Fatal(string(data))
	}
	m.SetFeatures(Features{Comm: true, Group: true})
	data, e = m.ControlJSON(c.ID)
	must(t, e)
	if !strings.Contains(string(data), "\"private\":false") || !strings.Contains(string(data), "\"contacts\":[]") || strings.Contains(string(data), "主控") {
		t.Fatal(string(data))
	}
	if _, e = m.Resolve(c.ID, "主控", ""); e == nil {
		t.Fatal("private disabled")
	}
	if e = m.SetContacts(c.ID, people, nil); e == nil {
		t.Fatal("edited disabled roster")
	}
	if _, e = m.Resolve(c.ID, "协作群", "组员乙"); e != nil {
		t.Fatal(e)
	}
	m.SetFeatures(Features{Comm: true, Private: true})
	data, e = m.ControlJSON(c.ID)
	must(t, e)
	if !strings.Contains(string(data), "\"group\":false") || strings.Contains(string(data), "协作群") {
		t.Fatal(string(data))
	}
	if _, e = m.Resolve(c.ID, "主控", ""); e != nil {
		t.Fatal(e)
	}
	if _, e = m.Resolve(c.ID, "协作群", "组员乙"); e == nil {
		t.Fatal("groups disabled")
	}
	must(t, m.SetComponent(c.ID, "wxbridge", false))
	if _, e = m.Resolve(c.ID, "主控", ""); e == nil {
		t.Fatal("disabled component")
	}
	if m.SetComponent(w.ID, "wxbridge", true) == nil {
		t.Fatal("bridge installed for work")
	}
}

func TestRosterAdmission(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := create(t, m, CreateRequest{Role: Comm, Target: w.ID})
	for _, v := range [][]Contact{
		nil, {{Name: "A"}, {Name: "a"}}, {{Name: " A"}}, {{Name: "x(1)"}}, {{Name: "【x】"}}, {{Name: "a/b"}}, {{Name: strings.Repeat("字", 33)}},
		{{Name: "x", Model: "bad value"}}, {{Name: "x", Agent: "other"}}, {{Name: "x", Effort: "ultra"}},
	} {
		if m.SetContacts(c.ID, v, nil) == nil {
			t.Fatal(v)
		}
	}
	for _, g := range []Group{
		{Name: "owner", Self: "A", Members: []string{"B"}},
		{Name: "G", Self: "A", Members: []string{"B", "b"}},
		{Name: "G", Self: "A", Members: []string{"B["}},
		{Name: "G", Self: "A"},
	} {
		if m.SetContacts(c.ID, []Contact{{Name: "Owner"}}, []Group{g}) == nil {
			t.Fatal(g)
		}
	}
	if r, _ := m.Get(c.ID); r.Contact != "主控" || len(r.Contacts) != 1 {
		t.Fatal(r)
	}
}

func TestStationChoiceAndDispatch(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "主控")
	rows := []Station{{Slot: 3, Label: " B站 ", Online: true}, {Slot: 1, Label: "A站", Online: true, Jobs: []string{"running"}}}
	if m.SetStations(c.ID, "multi", rows) == nil {
		t.Fatal("direct communication station")
	}
	must(t, m.SetStations(w.ID, "single", rows))
	rows[1].Jobs[0] = "done"
	if s, e := m.SelectStation(w.ID, 0); e != nil || s.Slot != 1 {
		t.Fatal(s, e)
	}
	if _, e := m.SelectStation(w.ID, 3); e == nil || m.UseStation(w.ID, 3) == nil {
		t.Fatal("single mode")
	}
	must(t, m.SetStations(w.ID, "single", rows))
	must(t, m.UseStation(w.ID, 3))
	if s, e := m.RouteStation(c.ID, w.ID, 0); e != nil || s.Slot != 3 || s.Label != "B站" {
		t.Fatal(s, e)
	}
	must(t, m.SetStations(w.ID, "multi", rows))
	if s, e := m.SelectStation(w.ID, 1); e != nil || s.Slot != 1 {
		t.Fatal(s, e)
	}
	if s, e := m.SelectStation(w.ID, 0); e != nil || s.Slot != 3 {
		t.Fatal(s, e)
	}
	for _, v := range []Station{{Slot: 3}, {Slot: 3, Online: true, Paused: true}, {Slot: 3, Online: true, Expired: true}} {
		rows[0] = v
		must(t, m.SetStations(w.ID, "multi", rows))
		if s, e := m.SelectStation(w.ID, 0); e != nil || s.Slot != 3 || s.Ready() {
			t.Fatal(s, e)
		}
		if _, e := m.RouteStation(c.ID, w.ID, 0); e == nil {
			t.Fatal("silent failover")
		}
	}
	for _, bad := range [][]Station{{{Slot: 0}}, {{Slot: 4}}, {{Slot: 2}, {Slot: 2}}, {{Slot: 1, Label: "x!"}}} {
		if m.SetStations(w.ID, "multi", bad) == nil {
			t.Fatal(bad)
		}
	}
	must(t, m.SetStations(w.ID, "single", rows[1:]))
	if s, e := m.SelectStation(w.ID, 0); e != nil || s.Slot != 1 {
		t.Fatal(s, e)
	}
	must(t, m.DisableLink(c.ID))
	if _, e := m.RouteStation(c.ID, w.ID, 1); e == nil {
		t.Fatal("stale dispatch")
	}
}
