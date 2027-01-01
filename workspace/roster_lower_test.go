package workspace

import (
	"bytes"
	"testing"
)

func TestRosterNameKey(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"İstanbul", "i\u0307stanbul"}, {"ISTANBUL", "istanbul"},
		{"Σ", "σ"}, {"AΣ", "aς"}, {"ΣΣΣ", "σσς"}, {"AΣB", "aσb"},
		{"AΣ\u0301", "aς\u0301"}, {"AΣ\u0301B", "aσ\u0301b"},
		{"A’Σ", "a’ς"}, {"AΣ.B", "aσ.b"}, {"A-Σ", "a-σ"},
		{"AΣ B", "aς b"}, {"Ａß １", "ａß １"}, {"A\u030a", "a\u030a"},
	} {
		if got := RosterNameKey(tc.raw); got != tc.want {
			t.Errorf("RosterNameKey(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestOfflineRosterLowerRejectsDuplicatesWithoutChanges(t *testing.T) {
	root := newOfflineTest(t)
	const original = `{"contacts":[{"name":"已保存"}],"groups":[{"name":"保留组","self":"助手","members":["甲"]}]}`
	offlineTestRun(t, root, original, 0, "set-contacts", "ws02")
	before := offlineTestGet(t, root, testStatePath)
	control := offlineTestGet(t, root, testCommPath+"contacts.json")
	for _, request := range []string{
		`{"contacts":[{"name":"İstanbul"},{"name":"i\u0307stanbul"}]}`,
		`{"contacts":[{"name":"AΣ"},{"name":"aς"}]}`,
		`{"contacts":[{"name":"İstanbul"}],"groups":[{"name":"保留组","self":"助手","members":["甲"]},{"name":"i\u0307stanbul","self":"助手","members":["乙"]}]}`,
		`{"contacts":[{"name":"AΣ"}],"groups":[{"name":"aς","self":"助手","members":["甲"]}]}`,
		`{"contacts":[{"name":"甲"}],"groups":[{"name":"组","self":"助手","members":["İ","i\u0307"]}]}`,
		`{"contacts":[{"name":"甲"}],"groups":[{"name":"组","self":"助手","members":["AΣ","aς"]}]}`,
	} {
		offlineTestRun(t, root, request, 2, "set-contacts", "ws02")
		if !bytes.Equal(before, offlineTestGet(t, root, testStatePath)) ||
			!bytes.Equal(control, offlineTestGet(t, root, testCommPath+"contacts.json")) {
			t.Fatal("duplicate roster replaced a saved contact or group")
		}
	}
	rows := nativeFixture()
	rows["ws02"]["groups"] = []Group{{Name: "组", Self: "助手", Members: []string{"AΣ", "aς"}}}
	if _, err := LoadNativeState(nativeInput(t, rows)); err == nil {
		t.Fatal("import accepted a duplicate group member")
	}
}

func TestOfflineRosterLowerRetainsOwnersOnImport(t *testing.T) {
	root := newOfflineTest(t)
	const request = `{"contacts":[{"name":"İstanbul","agent":"codex"},{"name":"istanbul","agent":"claude"},{"name":"AΣ","agent":"claude"},{"name":"aσ","agent":"codex"}],"groups":[{"name":"工作组","self":"i","members":["@İ","AΣ"],"agent":"codex"}]}`
	offlineTestRun(t, root, request, 0, "set-contacts", "ws02")
	inventory := offlineTestGet(t, root, testStatePath)
	control := offlineTestGet(t, root, testCommPath+"contacts.json")
	for range 2 {
		m, err := LoadNativeState(inventory)
		must(t, err)
		files, err := m.NativeControl("ws02")
		must(t, err)
		if !bytes.Equal(files["contacts.json"], control) || !bytes.Contains(control, []byte("İstanbul")) ||
			!bytes.Contains(control, []byte("@İ")) || !bytes.Contains(control, []byte("AΣ")) {
			t.Fatal("export changed the original spelling")
		}
		for _, tc := range []struct{ chat, sender, agent string }{
			{"İstanbul", "", "codex"}, {"i\u0307stanbul", "", "codex"},
			{"istanbul", "", "claude"}, {"ISTANBUL", "", "claude"},
			{"AΣ", "", "claude"}, {"aς", "", "claude"}, {"aσ", "", "codex"},
			{"工作组", "İ", "codex"}, {"工作组", "i\u0307", "codex"}, {"工作组", "aς", "codex"},
			{"工作组", "i", ""}, {"工作组", "aσ", ""}, {"工作组", "@İ", ""},
		} {
			route, err := m.Resolve("ws02", tc.chat, tc.sender)
			want := tc.agent != ""
			if (err == nil) != want || m.StoredPeer("ws02", "ws07", tc.chat, tc.sender) != want ||
				want && (route.Agent != tc.agent || route.WorkID != "ws07") {
				t.Fatal("roster owner changed", tc, route, err)
			}
		}
		inventory, err = m.NativeState()
		must(t, err)
	}
}
