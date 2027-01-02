package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

const nullableRoster = `{"contacts":[{"name":"甲","model":null,"effort":null},{"name":"乙","agent":"codex","model":"m.1","effort":null}],"groups":[{"name":"演示群","self":"助手","members":["甲","乙"],"agent":"codex","model":null,"effort":"ultra"},{"name":"项目","self":"助手","members":["甲"],"effort":null}]}`

func TestOfflineRootContactsNullableFields(t *testing.T) {
	root := newOfflineTest(t)
	steps, err := PlanPanel("POST", "/api/workspaces/ws02/contacts", []byte(nullableRoster))
	must(t, err)
	if len(steps) != 1 || !reflect.DeepEqual(steps[0].Argv, []string{"set-contacts", "ws02"}) {
		t.Fatal("unexpected panel route")
	}
	offlineTestRun(t, root, "", 0, "wxbridge-mode", "ws02", "manual")
	mode := offlineTestGet(t, root, testCommPath+"mode.json")
	expected := map[string]any{
		"id":       "ws02",
		"contacts": []Contact{{Name: "甲", Agent: "claude"}, {Name: "乙", Agent: "codex", Model: "m.1"}},
		"groups": []Group{
			{Name: "演示群", Self: "助手", Agent: "codex", Effort: "ultra", Members: []string{"甲", "乙"}},
			{Name: "项目", Self: "助手", Agent: "claude", Members: []string{"甲"}},
		},
	}
	var saved, control []byte
	// The panel's normalized request, a manual retry and the original input
	// must produce exactly the same bytes at the fixed test clock.
	for i, raw := range []string{nullableRoster, string(steps[0].Payload), nullableRoster} {
		got := offlineTestRun(t, root, raw, 0, "set-contacts", "ws02")
		if !reflect.DeepEqual(got, expected) {
			t.Fatal(got)
		}
		state := offlineTestGet(t, root, testStatePath)
		roster := offlineTestGet(t, root, testCommPath+"contacts.json")
		if i == 0 {
			saved, control = state, roster
		}
		if !bytes.Equal(saved, state) || !bytes.Equal(control, roster) || bytes.Contains(roster, []byte("null")) ||
			!bytes.Equal(mode, offlineTestGet(t, root, testCommPath+"mode.json")) {
			t.Fatal("equivalent requests produced different control data")
		}
		m, err := LoadNativeState(state)
		must(t, err)
		rec, ok := m.Get("ws02")
		if !ok || rec.Contact != "甲" || rec.Target != "ws07" || !reflect.DeepEqual(rec.Groups, expected["groups"]) ||
			!reflect.DeepEqual(rec.Contacts, expected["contacts"]) {
			t.Fatal("changed roster after reopen")
		}
	}
}

func TestOfflineRootContactsDiagnostics(t *testing.T) {
	root := newOfflineTest(t)
	offlineTestRun(t, root, nullableRoster, 0, "set-contacts", "ws02")
	before := offlineTestGet(t, root, testStatePath)
	control := offlineTestGet(t, root, testCommPath+"contacts.json")
	for _, tc := range []struct{ body, message string }{
		{"", "没有名单"},
		{" ", "名单不是 JSON"},
		{`{"contacts":`, "名单不是 JSON"},
		{`{"contacts":[{"name":"\ud800"}]}`, "名单不是 JSON"},
		{`{"groups":[]}`, "名单格式不对"},
		{`{"contacts":[],"contacts":[{"name":"a"}]}`, "名单格式不对"},
		{`{"contacts":[{"name":"甲"}],"extra":1}`, "名单格式不对"},
		{`{"contacts":null}`, offlineContactProblem},
		{`{"contacts":[],"groups":null}`, offlineContactProblem},
		{`{"contacts":[{"name":"甲","name":"乙"}]}`, offlineContactProblem},
		{`{"contacts":[{"name":"甲","agent":null}]}`, offlineContactProblem},
		{`{"contacts":[{"name":"甲","model":false}]}`, offlineContactProblem},
		{`{"contacts":[{"name":"甲","effort":0}]}`, offlineContactProblem},
		{`{"contacts":[{"name":"甲","effort":"ultra"}]}`, offlineContactProblem},
		{`{"contacts":[{"name":"甲(2)"}]}`, offlineContactProblem},
		{`{"contacts":[{"name":"A"},{"name":"a"}],"groups":false}`, offlineContactProblem},
		{`{"contacts":[{"name":"甲"}],"groups":null}`, offlineGroupProblem},
		{`{"contacts":[{"name":"甲"}],"groups":[{"name":"组","self":"助手","members":[]}]}`, offlineGroupProblem},
		{`{"contacts":[{"name":"甲"}],"groups":[{"name":"组","self":"助手","members":["乙"],"agent":null}]}`, offlineGroupProblem},
		{`{"contacts":[{"name":"甲"}],"groups":[{"name":"组","self":"助手","members":["乙"],"model":null,"model":"m"}]}`, offlineGroupProblem},
		{`{"contacts":[{"name":"甲"}],"groups":[{"name":"甲","self":"助手","members":["乙"]}]}`, offlineGroupProblem},
	} {
		err := offlineTestRun(t, root, tc.body, 2, "set-contacts", "ws02")
		var detail *SetupError
		if !errors.As(err.(error), &detail) || detail.Step != "参数校验" || detail.Message != tc.message {
			t.Fatalf("%q: %v, want %q", tc.body, err, tc.message)
		}
		if !bytes.Equal(before, offlineTestGet(t, root, testStatePath)) ||
			!bytes.Equal(control, offlineTestGet(t, root, testCommPath+"contacts.json")) {
			t.Fatal("an invalid request changed files")
		}
	}
}

func TestOfflineRootContactsHiddenLists(t *testing.T) {
	root := newOfflineTest(t)
	offlineTestPut(t, root, testLimits, []byte("COMM=group\n"))
	// Only the group is editable. Repeating a null selection on a hidden
	// person must be equivalent to having omitted it.
	const kept = `{"contacts":[{"name":"主控","model":null},{"name":"小李","agent":"codex","model":"test","effort":"high"}],"groups":[{"name":"组","self":"助手","members":["甲"],"model":null}]}`
	offlineTestRun(t, root, kept, 0, "set-contacts", "ws02")
	control := offlineTestGet(t, root, testCommPath+"contacts.json")
	if string(control) != `{"contacts": [], "groups": [{"name": "组", "self": "助手", "members": ["甲"], "agent": "claude"}], "private": false}`+"\n" {
		t.Fatal("unexpected visible selection", string(control))
	}
	before := offlineTestGet(t, root, testStatePath)
	offlineTestRun(t, root, strings.Replace(kept, `"model":"test"`, `"model":null`, 1), 3, "set-contacts", "ws02")
	if !bytes.Equal(before, offlineTestGet(t, root, testStatePath)) ||
		!bytes.Equal(control, offlineTestGet(t, root, testCommPath+"contacts.json")) {
		t.Fatal("cleared a hidden model")
	}
	offlineTestPut(t, root, testLimits, []byte("COMM=private,group\n"))
	offlineTestRun(t, root, "", 0, "fw-compat")
	if !bytes.Contains(offlineTestGet(t, root, testCommPath+"contacts.json"), []byte(`"model": "test"`)) {
		t.Fatal("lost hidden model on refresh")
	}
}

func TestOfflineRootContactsCompatibility(t *testing.T) {
	root := newOfflineTest(t)
	before := offlineTestGet(t, root, testStatePath)
	m, err := LoadNativeState(before)
	must(t, err)
	// The original manager method remains strict for stored event replay.
	if !errors.Is(m.SetContactsJSON("ws02", []byte(nullableRoster)), ErrInvalid) {
		t.Fatal("changed the historical event parser")
	}
	const single = `{"contacts":[{"name":"甲","model":null}]}`
	padded := single + strings.Repeat(" ", 16384-len(single))
	offlineTestRun(t, root, padded+" ", 2, "set-contacts", "ws02")
	if !bytes.Equal(before, offlineTestGet(t, root, testStatePath)) {
		t.Fatal("over-limit request changed state")
	}
	result := offlineTestRun(t, root, padded, 0, "set-contacts", "ws02")
	body, err := json.Marshal(result)
	must(t, err)
	if string(body) != `{"contacts":[{"name":"甲","agent":"claude"}],"groups":[],"id":"ws02"}` {
		t.Fatal("omitted groups must clear old rows", string(body))
	}
	offlineTestPut(t, root, "study/host.json", []byte("index"))
	saved := offlineTestGet(t, root, testStatePath)
	offlineTestRun(t, root, nullableRoster, 3, "set-contacts", "ws02")
	if !bytes.Equal(saved, offlineTestGet(t, root, testStatePath)) {
		t.Fatal("modified an indexed copy")
	}
}
