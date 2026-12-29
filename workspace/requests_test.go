package workspace

import (
	"fmt"
	"strings"
	"testing"
)

func TestJSONRequestValidation(t *testing.T) {
	m := New()
	w, e := m.CreateJSON(nil)
	must(t, e)
	c, e := m.CreateJSON([]byte(fmt.Sprintf(`{"role":"comm","target":%q,"cpus":1,"memoryMB":1024}`, w.ID)))
	must(t, e)
	if c.Contact != "主控" || c.Target != w.ID || c.Role != Comm {
		t.Fatal(c)
	}
	for _, raw := range []string{
		`{"cpus":0}`, `{"cpus":null}`, `{"cpus":true}`, `{"role":"work","target":""}`, `{"user":"ws05"}`,
		`{"Role":"work"}`, `{"role":"work","role":"comm"}`, `{"requireMihomo":false}`,
		`{"role":"comm","target":"ws01","contact":""}`, `{"role":"comm","target":"ws01","user":false}`,
		`{}` + strings.Repeat(" ", 512), `{}{}`, `[]`,
	} {
		if _, e = m.CreateJSON([]byte(raw)); e == nil {
			t.Fatal(raw)
		}
	}
	if len(m.List()) != 2 {
		t.Fatal("rejected requests changed state")
	}
	good := []byte(`{"contacts":[{"name":"A","agent":"codex"}],"groups":[{"name":"G","self":"bot","members":["x"]}]}`)
	must(t, m.SetContactsJSON(c.ID, good))
	for _, raw := range []string{
		`{"contacts":[{"name":"A","target":"ws02"}]}`,
		`{"contacts":[{"name":"A","agent":"codex","agent":"claude"}]}`,
		`{"contacts":[{"name":"A"}],"groups":null}`,
		`{"groups":[]}`, `{"contacts":[]}`, `{"contacts":[{"name":"A","agent":""}]}`,
		string(good) + strings.Repeat(" ", 16384),
	} {
		if e = m.SetContactsJSON(c.ID, []byte(raw)); e == nil {
			t.Fatal("accepted invalid roster")
		}
	}
	updated, _ := m.Get(c.ID)
	if updated.Contact != "A" || updated.Contacts[0].Agent != "codex" || updated.Groups[0].Agent != "claude" {
		t.Fatal(updated)
	}
}

func TestFileAndMessageLinkIndependence(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	other := create(t, m, CreateRequest{})
	c := pair(t, m, w, "主控")
	if m.AuthorizeFiles(c.ID, w.ID) == nil || m.SetFileLink(c.ID, Xfer{Keyed: true}) == nil || m.SetFileLink(c.ID, Xfer{Enabled: true, Keyed: true}) == nil {
		t.Fatal("file link skipped admission")
	}
	must(t, m.SetFileLink(c.ID, Xfer{Enabled: true}))
	must(t, m.SetFileLink(c.ID, Xfer{Enabled: true, Keyed: true}))
	must(t, m.DisableLink(c.ID))
	must(t, m.AuthorizeFiles(c.ID, w.ID))
	if m.Authorize(c.ID, w.ID) == nil || m.AuthorizeFiles(c.ID, other.ID) == nil {
		t.Fatal("confused grants")
	}
	must(t, m.SetComponent(w.ID, "files", false))
	if m.AuthorizeFiles(c.ID, w.ID) == nil {
		t.Fatal("disabled component")
	}
	must(t, m.Destroy(w.ID, true))
	got, _ := m.Get(c.ID)
	if got.Xfer.Enabled || got.Xfer.Keyed || got.Link.Enabled || got.Link.Paired {
		t.Fatal(got)
	}
}
