package workspace

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func testInvitation(s string) string {
	return pairPrefix + base64.RawURLEncoding.EncodeToString([]byte(s))
}

const sampleEnvelope = `{"v":2,"endpoint":"ws://127.0.0.1:6768","deviceToken":"test-mark","publicKeyB64":"not-a-key"}`

func TestInvitationValidation(t *testing.T) {
	valid := testInvitation(sampleEnvelope)
	if !ValidPairing(valid, 6768) || ValidPairing(valid, 6769) {
		t.Fatal("endpoint")
	}
	for _, extra := range []string{`"relay":null`, `"scope":"all"`, `"extra":false`, `"v":2`, `"pairedDeviceId":"a b"`, `"hostDescriptor":null`} {
		if ValidPairing(testInvitation(sampleEnvelope[:len(sampleEnvelope)-1]+","+extra+"}"), 6768) {
			t.Fatal(extra)
		}
	}
	for _, v := range []string{"", valid + "\n", valid + "=", pairPrefix + strings.Repeat("A", 1901), testInvitation(strings.ReplaceAll(sampleEnvelope, "test-mark", " ")), testInvitation(strings.ReplaceAll(sampleEnvelope, "test-mark", "a://b")), testInvitation(sampleEnvelope + "{}")} {
		if ValidPairing(v, 6768) {
			t.Fatal("unexpected acceptance")
		}
	}
}
func TestJournalProjection(t *testing.T) {
	const browser = "http://127.0.0.1:6768/"
	pair := testInvitation(sampleEnvelope)
	with := browser + "private-query\n" + pair + "\n" + pairPrefix + "bad"
	for _, tc := range []struct {
		recent, current, source string
		paired                  bool
	}{
		{with, "", "recent", true},
		{"", with, "invocation", true},
		{browser, with, "recent", false},
		{pair, browser, "invocation", false},
		{browser + "home", "", "recent", false},
	} {
		got, e := ObserveStartupLinks(6768, tc.recent, tc.current)
		if e != nil || !got.Browser || got.Source != tc.source || got.Pairing != tc.paired {
			t.Fatal(got, e)
		}
		data, _ := json.Marshal(got)
		if strings.Contains(string(data), pair) || strings.Contains(string(data), "private") {
			t.Fatal("leak")
		}
	}
	if _, e := ObserveStartupLinks(6768, "http://127.0.0.1:67680/", ""); e == nil {
		t.Fatal("port prefix")
	}
}

func TestOfferLifecycle(t *testing.T) {
	m := New()
	r, e := m.Create(CreateRequest{})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.Access(r.ID, true, AccessFixture{}); e == nil {
		t.Fatal("stopped access")
	}
	if e = m.Start(r.ID); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		exit, code int
		step       string
	}{
		{3, 6, "Orca 配对码"}, {4, 3, "Orca 版本"}, {5, 6, "Orca 配对码"}, {1, 6, "Orca 配对码"}} {
		_, e := m.Access(r.ID, true, AccessFixture{Exit: tc.exit})
		var problem *SetupError
		if !errors.As(e, &problem) || problem.Code != tc.code || problem.Step != tc.step {
			t.Fatal(e)
		}
	}
	if view, e := m.Access(r.ID, true, AccessFixture{}); e != nil || !view.Pairing || view.Browser {
		t.Fatal(view, e)
	}
	if _, e := m.Access(r.ID, true, AccessFixture{WrongPort: true}); e == nil {
		t.Fatal("cross allocation")
	}
	if view, e := m.Access(r.ID, false, AccessFixture{WrongPort: true, Rotated: true}); e != nil || view.Pairing || !view.Browser || view.Source != "invocation" {
		t.Fatal(view, e)
	}
	if e = m.Destroy(r.ID, true); e != nil {
		t.Fatal(e)
	}
	if _, e = m.Access(r.ID, true, AccessFixture{}); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
}
