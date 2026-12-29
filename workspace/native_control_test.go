package workspace

import (
	"bytes"
	"maps"
	"math"
	"reflect"
	"strings"
	"testing"
)

func controlFixture(t *testing.T) (*Manager, string) {
	t.Helper()
	m := New()
	w, e := m.Create(CreateRequest{User: "labone"})
	if e != nil {
		t.Fatal(e)
	}
	c, e := m.Create(CreateRequest{Role: Comm, Target: w.ID, Contact: "主控", User: "labtwo"})
	if e != nil {
		t.Fatal(e)
	}
	if w.State != "stopped" || c.State != "stopped" {
		t.Fatal("fixture must be stopped")
	}
	return m, c.ID
}

func mustNativeFiles(t *testing.T, m *Manager, id string) map[string][]byte {
	t.Helper()
	files, e := m.NativeControl(id)
	if e != nil {
		t.Fatal(e)
	}
	if mode, seq, e := m.CheckNativeControl(id, files); e != nil || mode != "" || seq != 0 {
		t.Fatal(mode, seq, e)
	}
	return files
}

func TestNativeControlRendering(t *testing.T) {
	m, id := controlFixture(t)
	f := mustNativeFiles(t, m, id)
	if len(f) != 2 || string(f["target-home"]) != "/home/labone\n" || string(f["contacts.json"]) != `{"contacts": [{"name": "主控", "agent": "claude"}]}`+"\n" {
		t.Fatal(f)
	}
	f["contacts.json"][0] = '!'
	f["target-home"][1] = '!'
	delete(f, "target-home")
	m.records[id].Contacts = nil // original single-contact record
	delete(m.records[id].Components, "wxbridge")
	f = mustNativeFiles(t, m, id)
	if len(f) != 2 || f["contacts.json"][0] != '{' || string(f["target-home"]) != "/home/labone\n" {
		t.Fatal(f)
	}
	if e := m.SetContacts(id, []Contact{{Name: "值班\"甲\",:<&>\u2028乙\u2029丙", Agent: "codex", Model: "demo.1", Effort: "ultra"}, {Name: "候补"}}, []Group{
		{Name: "群聊", Self: "助手", Members: []string{"甲", "乙"}, Agent: "codex", Effort: "high"},
	}); e != nil {
		t.Fatal(e)
	}
	const private = `[{"name": "值班\"甲\",:<&>` + "\u2028乙\u2029丙" + `", "agent": "codex", "model": "demo.1", "effort": "ultra"}, {"name": "候补", "agent": "claude"}]`
	const groups = `[{"name": "群聊", "self": "助手", "members": ["甲", "乙"], "agent": "codex", "effort": "high"}]`
	before, _ := m.Get(id)
	for _, tc := range []struct {
		features Features
		want     string
	}{
		{Features{true, true, true}, `{"contacts": ` + private + `, "groups": ` + groups + `}`},
		{Features{true, true, false}, `{"contacts": ` + private + `, "group": false}`},
		{Features{true, false, true}, `{"contacts": [], "groups": ` + groups + `, "private": false}`},
		{Features{}, `{"contacts": [], "private": false, "group": false}`},
	} {
		m.SetFeatures(tc.features)
		got := mustNativeFiles(t, m, id)
		if string(got["contacts.json"]) != tc.want+"\n" {
			t.Fatalf("%+v: %s", tc.features, got["contacts.json"])
		}
		if tc.features.Comm {
			alt, e := m.ControlJSON(id)
			if e != nil {
				t.Fatal(e)
			}
			if _, _, e = m.CheckNativeControl(id, map[string][]byte{"contacts.json": alt}); e != nil {
				t.Fatal(e)
			}
		}
	}
	after, _ := m.Get(id)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("disabled features mutated the host roster")
	}
	m.SetFeatures(Features{true, true, true})
	if got := mustNativeFiles(t, m, id); !bytes.Contains(got["contacts.json"], []byte(private)) {
		t.Fatal("private list lost")
	}
}

func TestNativeControlModeRequest(t *testing.T) {
	m, id := controlFixture(t)
	if e := m.SetComponent(id, "wxbridge", false); e != nil {
		t.Fatal(e)
	}
	f := mustNativeFiles(t, m, id)
	if b, ok := f["off"]; !ok || len(b) != 0 {
		t.Fatal("missing disabled flag")
	}
	for _, tc := range []struct {
		mode string
		seq  int64
		line string
	}{
		{"manual", 0, `{"mode": "manual", "seq": 0}`},
		{"auto", 1700000000123, `{"mode": "auto", "seq": 1700000000123}`},
		{"auto", math.MaxInt64, `{"mode": "auto", "seq": 9223372036854775807}`},
	} {
		data, e := NativeMode(tc.mode, tc.seq)
		if e != nil || string(data) != tc.line+"\n" {
			t.Fatal(string(data), e)
		}
		f["mode.json"] = data
		if mode, seq, e := m.CheckNativeControl(id, f); e != nil || mode != tc.mode || seq != tc.seq {
			t.Fatal(mode, seq, e)
		}
	}
	for _, seq := range []string{"false", "-1", "1.0", "1e2", `"1"`, "null", "9223372036854775808"} {
		f["mode.json"] = []byte(`{"mode":"auto","seq":` + seq + `}`)
		if mode, n, e := m.CheckNativeControl(id, f); e == nil || mode != "" || n != 0 {
			t.Fatalf("accepted %q", seq)
		}
	}
	for _, bad := range []string{`{}`, `{"mode":"manual"}`, `{"mode":"AUTO","seq":0}`, `{"mode":"manual","seq":0,"seq":1}`, `{"mode":"manual","seq":1,"id":"ws02"}`, `{"Mode":"manual","seq":1}`, `{"mode":"auto","seq":1}{}`} {
		f["mode.json"] = []byte(bad)
		if _, _, e := m.CheckNativeControl(id, f); e == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	if _, e := NativeMode("auto", -1); e == nil {
		t.Fatal("negative sequence")
	}
	if _, e := NativeMode("idle", 2); e == nil {
		t.Fatal("unknown mode")
	}
	delete(f, "mode.json")
	delete(f, "off")
	if _, _, e := m.CheckNativeControl(id, f); e == nil {
		t.Fatal("omitted disabled flag")
	}
	f["off"] = []byte("\n")
	if _, _, e := m.CheckNativeControl(id, f); e == nil {
		t.Fatal("nonempty disabled flag")
	}
	got := mustNativeFiles(t, m, id)
	if len(got) != 3 {
		t.Fatal("mode check unexpectedly updated manager")
	}
}

func TestNativeControlIdentity(t *testing.T) {
	m, id := controlFixture(t)
	f := mustNativeFiles(t, m, id)
	for _, bad := range []string{"", `{}`, `{"contacts":[]}`, `{"contacts":null}`, `{"contacts":[{"name":"主控","agent":"claude"}],"groups":[]}`,
		`{"contacts":[{"name":"主控","agent":"claude","name":"主控"}]}`,
		`{"contacts":[{"Name":"主控","agent":"claude"}]}`,
		`{"contacts":[{"name":"主控","agent":"claude"}],"\u0063ontacts":[{"name":"主控","agent":"claude"}]}`,
		`{"contacts":[{"name":"主控","agent":"codex"}]}`, `{"contacts":[{"name":"主控","agent":"claude"}]}{}`,
		`{"contacts":[{"name":"主控","agent":"claude"}]}` + strings.Repeat(" ", 16384),
	} {
		c := maps.Clone(f)
		c["contacts.json"] = []byte(bad)
		if _, _, e := m.CheckNativeControl(id, c); e == nil {
			t.Fatalf("accepted %q", bad[:min(120, len(bad))])
		}
	}
	for name, value := range map[string]string{"off": "", "target-home": "/home/ws01\n", "../off": "", "control/contacts.json": "{}", "mode.JSON": "{}", "contacts.json": "\xff"} {
		c := maps.Clone(f)
		c[name] = []byte(value)
		if _, _, e := m.CheckNativeControl(id, c); e == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	if _, _, e := m.CheckNativeControl(id, nil); e == nil {
		t.Fatal("missing roster")
	}
	if _, e := m.NativeControl("ws08"); e != ErrNotFound {
		t.Fatal(e)
	}
	if _, e := m.NativeControl("ws01"); e != ErrDenied {
		t.Fatal(e)
	}
	f["contacts.json"] = []byte(` { "contacts": [ { "agent":"claude", "name": "\u4e3b控" } ] } `)
	if _, _, e := m.CheckNativeControl(id, f); e != nil {
		t.Fatal(e)
	}
	m.records["ws01"].generation++
	if _, _, e := m.CheckNativeControl(id, f); e != ErrDenied {
		t.Fatal("accepted a reused target")
	}
	m.records["ws01"].generation--
	m.records[id].State = "destroyed"
	if _, e := m.NativeControl(id); e != ErrDenied {
		t.Fatal("accepted retired comm")
	}
}

func TestNativeControlExactRecipients(t *testing.T) {
	m, id := controlFixture(t)
	people := []Contact{{Name: "甲"}, {Name: "乙�🌤"}}
	groups := []Group{{Name: "群", Self: "助手", Members: []string{"甲", "乙"}}}
	if e := m.SetContacts(id, people, groups); e != nil {
		t.Fatal(e)
	}
	original := mustNativeFiles(t, m, id)
	names := string(original["contacts.json"])
	for _, tc := range []struct {
		replacement string
		valid       bool
	}{
		{`\ufffd\ud83c\udf24`, true},
		{`\ud800\ud83c\udf24`, false},
		{`\udc00\ud83c\udf24`, false},
	} {
		alt := maps.Clone(original)
		alt["contacts.json"] = []byte(strings.Replace(names, "�🌤", tc.replacement, 1))
		if _, _, e := m.CheckNativeControl(id, alt); (e == nil) != tc.valid {
			t.Fatal(tc, e)
		}
	}
	if e := m.SetContacts(id, []Contact{people[1], people[0]}, groups); e != nil {
		t.Fatal(e)
	}
	if _, _, e := m.CheckNativeControl(id, original); e == nil {
		t.Fatal("old primary allowed")
	}
	groups[0].Members = []string{"乙"}
	if e := m.SetContacts(id, people, groups); e != nil {
		t.Fatal(e)
	}
	if _, _, e := m.CheckNativeControl(id, original); e == nil {
		t.Fatal("removed member allowed")
	}
	m.SetFeatures(Features{Comm: true, Private: true})
	if _, _, e := m.CheckNativeControl(id, original); e == nil {
		t.Fatal("hidden group restored")
	}
}
