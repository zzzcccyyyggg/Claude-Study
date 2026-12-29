package orca

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestClientEnvelopeRetryIDs(t *testing.T) {
	for _, id := range []string{strings.Repeat("界", 86), strings.Repeat("界", 200), strings.Repeat("界", 201), " outer ", "two\nlines", ""} {
		encoded, err := json.Marshal(id)
		if err != nil {
			t.Fatal(err)
		}
		data := `{"ok":false,"error":{"code":"connection_closed","data":{"orchestrationRequestId":` + string(encoded) + `}}}`
		expected := id
		if len([]rune(expected)) > 200 {
			expected = ""
		}
		v := DecodeEnvelope("send", []byte(data))
		if v.Why != "unreachable" || v.Retry != expected {
			t.Fatal("invalid transport retry ID")
		}
		for _, tc := range []struct {
			observation, stages, why string
			retry, started           bool
		}{
			{"permission", `["turn_started"]`, "blocked", true, false},
			{"incarnation_replaced", `["turn_started"]`, "no-terminal", false, false},
			{"waiting", `[]`, "busy", true, false},
			{"waiting", `[{},null,1,"turn_started"]`, "", false, true},
			{"unsupported", `[]`, "", false, false},
		} {
			data := `{"ok":true,"result":{"send":{"accepted":true,"prompt":{"requestId":` + string(encoded) + `,"observation":"` + tc.observation + `","stages":` + tc.stages + `}}}}`
			v := DecodeEnvelope("send", []byte(data))
			retry := ""
			if tc.retry {
				retry = id
			}
			if v.RequestID != id || v.Retry != retry || v.Started != tc.started || v.Why != tc.why {
				t.Fatal("incorrect prompt projection", tc.observation)
			}
		}
	}
	v := DecodeEnvelope("send", []byte(`{"ok":true,"result":{"send":{"accepted":true,"prompt":{"requestId":4,"observation":"permission"}}}}`))
	if v.Why != "blocked" || v.Retry != "" || v.RequestID != "" {
		t.Fatal(v)
	}
}

func TestClientEnvelopeScreen(t *testing.T) {
	for _, tc := range []struct {
		fields, why string
		tail        []string
	}{
		{`"tail":["a","b"]`, "", []string{"a", "b"}},
		{`"source":null,"tail":["首行",[],12,{},"末行"]`, "", []string{"首行", "", "", "", "末行"}},
		{`"source":"screen","tail":"字a"`, "", []string{"字", "a"}},
		{`"source":"","tail":["hidden"]`, "unreachable", nil},
		{`"source":"log","tail":["hidden"]`, "unreachable", nil},
		{`"source":[],"tail":["hidden"]`, "unreachable", nil},
		{`"source":"","status":"exited","tail":["hidden"]`, "no-terminal", nil},
	} {
		body := `{"ok":true,"result":{"send":{"accepted":"ignored"},"terminal":{"handle":"term_demo",` + tc.fields + `}}}`
		v := DecodeEnvelope("read", []byte(body))
		if v.Why != tc.why || !slices.Equal(v.Lines, tc.tail) || tc.why == "" && v.Handle != "term_demo" {
			t.Fatal(tc.fields, v)
		}
	}
}

func TestClientEnvelopeCaseAndTimeout(t *testing.T) {
	for _, tc := range []struct{ kind, raw, why string }{
		{"wait", `{"OK":true,"result":{"wait":{"satisfied":true}}}`, "unreachable"},
		{"send", `{"ok":true,"result":{"Send":{"Accepted":true,"Prompt":{"Stages":["turn_started"]}}}}`, "rejected"},
		{"send", `{"ok":true,"result":{"send":{"accepted":true,"prompt":{"Stages":["turn_started"]}}}}`, "busy"},
		{"wait", `{"ok":true,"result":{"Wait":{"Satisfied":true}}}`, ""},
		{"wait", `{"ok":true,"result":{"wait":{"satisfied":1,"blockedReason":8}}}`, ""},
		{"wait", `{"ok":false,"error":{"code":"TIMEOUT"}}`, ""},
		{"wait", `{"ok":false,"error":{"message":"  timeout  "}}`, ""},
		{"wait", `{"ok":false,"error":{"code":"cli_timeout"}}`, "unreachable"},
		{"read", `{"ok":false,"error":{"code":"timeout"}}`, "unreachable"},
		{"create", `{"ok":false,"error":{"code":"terminal_exited"}}`, "rejected"},
		{"wait", "", "unreachable"},
	} {
		v := DecodeEnvelope(tc.kind, []byte(tc.raw))
		if v.Why != tc.why || v.Started || v.Idle || v.Exited || v.Blocked != "" {
			t.Fatal(tc.kind, v)
		}
	}
	if v := DecodeEnvelope("wait", []byte(strings.Repeat(" ", 2<<20)+`{"ok":true}`)); v.Why != "unreachable" {
		t.Fatal("oversized envelope")
	}
}

func TestClientListProjectsStringsBeforeBinding(t *testing.T) {
	v := DecodeEnvelope("list", []byte(`{"ok":true,"result":{"terminals":[
        {"handle":"unbound","title":"legacy","connected":false},
        {"handle":"term_ok","paneTitle":"panel","title":"ignored","worktreePath":"/example","connected":0},
        {"handle":"term_ok","connected":null},{"handle":""},{"handle":7},{"Handle":"term_hidden"},null
    ]}}`))
	expected := []Terminal{
		{Handle: "unbound", Title: "legacy"},
		{Handle: "term_ok", Title: "panel", Connected: true, Worktree: "/example"},
		{Handle: "term_ok", Connected: true}, {Connected: true},
	}
	if v.Why != "" || !slices.Equal(v.Terminals, expected) {
		t.Fatal(v)
	}
	c := DecodeEnvelope("create", []byte(`{"ok":true,"result":{"handle":"unbound","nested":{"handle":"term_ok"}}}`))
	if c.Handle != "term_ok" {
		t.Fatal("create reused permissive listing semantics")
	}
}
