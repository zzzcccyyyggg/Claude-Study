package orca

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func nativeRetryHarness(t *testing.T) *backendHarness {
	t.Helper()
	h := &backendHarness{t: t, now: time.Unix(1700000000, 0)}
	h.q = NewWithClock(func() time.Time { return h.now })
	item, err := h.q.Submit("ws01", "ext-codex", "codex", "核对 @合成/表格.txt")
	if err != nil {
		t.Fatal(err)
	}
	h.id = item.ID
	return h
}

func pendingRetryHarness(t *testing.T) *backendHarness {
	t.Helper()
	h := nativeRetryHarness(t)
	saved := SavedRetry{Handle: "term_a", RequestID: "request-1"}
	if err := h.b.RestoreRetry(h.q, &Fixture{}, h.id, &h.turn, saved); err != nil {
		t.Fatal(err)
	}
	if got, ok := h.turn.SavedRetry(); !ok || got != saved || h.q.Begin(h.id) || h.q.Ready(h.id) {
		t.Fatal("restored as fresh work", got)
	}
	h.run(Frame{Kind: "open"}, "refuse")
	h.run(Frame{Kind: "open", Retry: "request-2"}, "refuse")
	h.run(Frame{Kind: "open", Retry: saved.RequestID}, "list")
	return h
}

func TestSavedRetryKeepsReceiptOnTimeout(t *testing.T) {
	h := pendingRetryHarness(t)
	h.ok("list", agentList, "before")
	h.ok("before", agentBefore, "send")
	frame := func(env string) Frame {
		return Frame{Kind: "send", Handle: "term_a", Retry: "request-1", Envelope: json.RawMessage(env)}
	}
	for _, bad := range []string{
		`{"ok":true,"result":{"send":{"accepted":true,"prompt":{"stages":["turn_started"]}}}}`,
		`{"ok":true,"result":{"send":{"accepted":true,"prompt":{"stages":["turn_started"],"requestId":"other"}}}}`,
		`{"ok":false,"error":{"code":"connection_closed","data":{"orchestrationRequestId":"other"}}}`,
	} {
		h.run(frame(bad), "refuse")
	}
	// A missing transport receipt cannot turn an existing one into a
	// new queue claim. The confirmation must still use the original ID.
	next := h.run(frame(`{"ok":false,"error":{"code":"runtime_timeout"}}`), "open")
	if next.Retry != "request-1" || next.Delay != 10 || h.q.Ready(h.id) {
		t.Fatal(next)
	}
	h.now = h.now.Add(10 * time.Second)
	h.run(Frame{Kind: "open", Retry: next.Retry}, "list")
	h.ok("list", agentList, "before")
	h.ok("before", agentBefore, "send")
	ok := frame(`{"ok":true,"result":{"send":{"accepted":true,"prompt":{"stages":["turn_started"],"requestId":"request-1"}}}}`)
	h.run(ok, "wait")
	h.run(ok, "refuse")
	if _, pending := h.turn.SavedRetry(); pending {
		t.Fatal("kept a resolved receipt")
	}
	if screen, found := h.turn.SavedScreen(); !found || screen.Handle != "term_a" {
		t.Fatal(screen)
	}
}

func TestSavedRetryNeverAdoptsAnotherPane(t *testing.T) {
	for _, list := range []string{
		`{"terminals":[]}`,
		`{"terminals":[{"handle":"term_b","title":"ext-codex"}]}`,
		`{"terminals":[{"handle":"term_a","title":"ext-codex","connected":false}]}`,
		`{"terminals":[{"handle":"term_a","title":"ext-claude"}]}`,
		`{"terminals":[{"handle":"term_a","title":"ext-codex"},{"handle":"term_a","title":"ext-codex"}]}`,
	} {
		h := pendingRetryHarness(t)
		if v := h.ok("list", list, "failed"); v.Reason != "no-terminal" || len(h.q.Pending()) != 0 {
			t.Fatal(v)
		}
	}
	for _, failure := range []string{
		`{"ok":false,"error":{"code":"request_expired"}}`,
		`{"ok":true,"result":{"send":{"accepted":true,"prompt":{"observation":"incarnation_replaced","requestId":"request-1"}}}}`,
	} {
		h := pendingRetryHarness(t)
		h.ok("list", agentList, "before")
		h.ok("before", `{"terminal":{"tail":["90% context left"]}}`, "refuse")
		h.ok("before", agentBefore, "send")
		h.run(Frame{Kind: "send", Handle: "term_a", Retry: "request-1", Envelope: json.RawMessage(failure)}, "failed")
		if len(h.q.Pending()) != 0 {
			t.Fatal("issued fresh work on expired receipt")
		}
	}
}

func TestSavedRetryRejectInvalidRegistration(t *testing.T) {
	for _, tc := range []struct {
		backend         Backend
		handle, receipt string
	}{
		{NewIsolatedBackend(), "term_a", "r"},
		{Backend{targets: &TargetConfig{}}, "term_a", "r"},
		{Backend{legacySubmittedText: true}, "term_a", "r"},
		{Backend{}, "term_a", ""},
		{Backend{}, "term_a", " "},
		{Backend{}, "term_a", "bad\nrequest"},
		{Backend{}, "term_a", strings.Repeat("号", 201)},
		{Backend{}, "term_fixture-0000000000000000", "r"},
		{Backend{}, "term/other", "r"},
	} {
		h := nativeRetryHarness(t)
		var source Fixture
		if err := tc.backend.RestoreRetry(h.q, &source, h.id, &h.turn, SavedRetry{tc.handle, tc.receipt}); err == nil ||
			!h.q.Ready(h.id) || len(source.panes) != 0 || len(tc.backend.bindings) != 0 {
			t.Fatal("invalid registration mutated ownership")
		}
	}
}
