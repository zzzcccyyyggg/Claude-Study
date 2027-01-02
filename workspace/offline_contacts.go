package workspace

import (
	"encoding/json"
	"unicode/utf8"
)

const (
	offlineContactProblem = "名单不对：1 到 5 个，名字 1 到 32 个字、不重复、不能有括号，智能体是 claude 或 codex；模型只能是字母、数字、点、下划线、连字符；强度要是这个智能体认的"
	offlineGroupProblem   = "群不对：最多 5 个群；群名、小号在群里的名字、成员名 1 到 32 个字、不能有括号，群名不能和别的群、微信号重名；每个群 1 到 10 个成员、不重复"
)

// parseOfflineContacts follows contacts.parse_request for the bounded
// --offline-root input. Reuse the panel's item decoder: only model and effort
// accept null. Leave requestFields and SetContactsJSON strict for old replays.
func parseOfflineContacts(raw []byte) ([]Contact, []Group, error) {
	fail := func(message string) ([]Contact, []Group, error) {
		return nil, nil, &SetupError{2, "参数校验", message}
	}
	if len(raw) == 0 {
		return fail("没有名单")
	}
	if !utf8.Valid(raw) || !json.Valid(raw) || !pairedRosterEscapes(raw) {
		return fail("名单不是 JSON")
	}
	fields := stateObject(raw)
	if !fields.allowed([]string{"contacts", "groups"}) || fields["contacts"] == nil {
		return fail("名单格式不对")
	}

	// Decode and check the private list before looking at group entries.
	// Even if both lists are invalid, the original reports this one first.
	var entries []json.RawMessage
	if !fields.read("contacts", &entries) || len(entries) < 1 || len(entries) > 5 {
		return fail(offlineContactProblem)
	}
	people := make([]Contact, len(entries))
	for i, item := range entries {
		person, err := panelPerson(item, nil)
		if err != nil {
			return fail(offlineContactProblem)
		}
		people[i] = person
	}
	if !validateContacts(people, nil) {
		return fail(offlineContactProblem)
	}

	var groups []json.RawMessage
	if !fields.optional("groups", &groups) || len(groups) > 5 {
		return fail(offlineGroupProblem)
	}
	rooms := make([]Group, len(groups))
	for i, item := range groups {
		if _, err := panelPerson(item, &rooms[i]); err != nil {
			return fail(offlineGroupProblem)
		}
	}
	if !validateContacts(people, rooms) {
		return fail(offlineGroupProblem)
	}
	return people, rooms, nil
}
