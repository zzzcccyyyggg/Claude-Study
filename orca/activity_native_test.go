package orca

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNativeTurnsRoundTrip(t *testing.T) {
	var l, imported ActivityLedger
	targets := map[string]string{"claude": "ext-claude", "codex": "ext-codex"}
	at := func(s int64) time.Time { return time.Unix(s, 125000000) }
	l.Start("甲", "ext-claude", at(10))
	l.Start("甲", "ext-codex", at(12))
	l.End("甲", "ext-claude", at(14))
	l.Start("甲", "ext-claude", at(14))
	l.End("甲", "ext-claude", at(14))
	l.Start("乙", "ext-claude", at(17))
	raw, err := l.ExportTurns("甲", targets)
	want := `[{"target":"claude","start":10.125,"end":14.125},{"target":"codex","start":12.125,"end":null},{"target":"claude","start":14.125,"end":14.125}]`
	if err != nil || string(raw) != want {
		t.Fatal(string(raw), err)
	}
	// Thread names belong to the destination allocation. Only the
	// corresponding agent labels cross the native file boundary.
	next := map[string]string{"claude": "claude-current", "codex": "codex-current"}
	if err := imported.ImportTurns("甲", raw, next, []string{"codex-current"}, at(20)); err != nil {
		t.Fatal(err)
	}
	if again, e := imported.ExportTurns("甲", next); e != nil || !bytes.Equal(again, raw) {
		t.Fatal(string(again), e)
	}
	if got, e := imported.ExportTurns("乙", next); e != nil || string(got) != "[]" {
		t.Fatal(got, e)
	}
	imported.End("甲", "codex-current", at(30))
	imported.Start("乙", "other", at(80))
	contacts := []string{"乙", "甲"}
	expect := func(sec, offset int64, owners ...string) {
		t.Helper()
		if got := imported.Owners(contacts, at(sec).UnixNano()+offset, at(100)); !slices.Equal(got, owners) {
			t.Fatalf("%d+%dns: got %v want %v", sec, offset, got, owners)
		}
	}
	expect(5, -1)
	expect(5, 0, "甲")
	expect(75, 0, "乙", "甲")
	expect(90, 0, "乙", "甲")
	expect(90, 1, "乙")
	imported.RevokeTarget("甲", "codex-current")
	expect(75, 0, "乙")
	imported.Revoke("乙")
	expect(75, 0)
}

func TestNativeTurnsReconcile(t *testing.T) {
	var l ActivityLedger
	targets := map[string]string{"a": "thread-a", "b": "thread-b", "c": "thread-c"}
	raw := []byte(`[{"target":"a","start":1.1e1},{"end":null,"start":12,"target":"b"}]`)
	if err := l.ImportTurns("甲", raw, targets, []string{"thread-b", "thread-c"}, time.Unix(23, 500000000)); err != nil {
		t.Fatal(err)
	}
	got, err := l.ExportTurns("甲", targets)
	if err != nil || string(got) != `[{"target":"a","start":11,"end":23.5},{"target":"b","start":12,"end":null}]` {
		t.Fatal(string(got), err)
	}
	// Closing a second time cannot extend an already closed turn.
	l.End("甲", "thread-a", time.Unix(300, 0))
	l.RevokeTarget("甲", "thread-b")
	if !l.ActiveAt("甲", time.Unix(83, 500000000).UnixNano(), time.Unix(1000, 0)) ||
		l.ActiveAt("甲", time.Unix(83, 500000001).UnixNano(), time.Unix(1000, 0)) {
		t.Fatal("restart grace")
	}
	l.Start("乙", "thread-a", time.Unix(11, 0))
	if err = l.ImportTurns("甲", []byte("[]"), targets, []string{"thread-b"}, time.Unix(301, 0)); err != nil {
		t.Fatal(err)
	}
	if got := l.Owners([]string{"甲", "乙"}, time.Unix(30, 0).UnixNano(), time.Unix(301, 0)); !slices.Equal(got, []string{"乙"}) {
		t.Fatal(got)
	}
}

func TestNativeTurnsLastClosed(t *testing.T) {
	var l ActivityLedger
	at := time.Unix(17, 123456789)
	targets := map[string]string{"codex": "thread", "claude": "other"}
	raw := []byte(`[{"target":"codex","start":17.123456789,"end":18},{"target":"claude","start":18,"end":null}]`)
	if err := l.ImportTurns("甲", raw, targets, []string{"thread", "other"}, time.Unix(20, 0)); err != nil {
		t.Fatal(err)
	}
	if !l.LastTurnClosed("甲", "thread", at) || l.LastTurnClosed("乙", "thread", at) ||
		l.LastTurnClosed("甲", "other", time.Unix(18, 0)) || l.LastTurnClosed("甲", "thread", at.Add(time.Nanosecond)) {
		t.Fatal("incorrect peer, thread, closure or timestamp")
	}
	if got, err := l.ExportTurns("甲", targets); err != nil || !bytes.Equal(got, raw) {
		t.Fatal("inspection rewrote activity", string(got), err)
	}
	l.Start("甲", "thread", time.Unix(19, 0))
	if l.LastTurnClosed("甲", "thread", at) {
		t.Fatal("found a superseded interval")
	}
	l.End("甲", "thread", time.Unix(19, 0))
	l.Start("甲", "thread", time.Unix(19, 0))
	if l.LastTurnClosed("甲", "thread", time.Unix(19, 0)) {
		t.Fatal("an older turn at the same instant hid an open interval")
	}
}

func TestNativeTurnsLimit(t *testing.T) {
	var l ActivityLedger
	targets := map[string]string{"agent": "thread"}
	item := `{"target":"agent","start":1,"end":1}`
	src := "[" + strings.Repeat(item+",", 49) + item + "]"
	if err := l.ImportTurns("甲", []byte(src), targets, nil, time.Unix(2, 0)); err != nil {
		t.Fatal(err)
	}
	if err := l.ImportTurns("甲", []byte(src[:len(src)-1]+","+item+"]"), targets, nil, time.Unix(2, 0)); err == nil {
		t.Fatal("accepted 51 turns")
	}
	if got, err := l.ExportTurns("甲", targets); err != nil || string(got) != src {
		t.Fatal("failed load lost history", err)
	}
	l.Start("甲", "thread", time.Unix(2, 0))
	want := "[" + strings.Repeat(item+",", 49) + `{"target":"agent","start":2,"end":null}]`
	if got, e := l.ExportTurns("甲", targets); e != nil || string(got) != want {
		t.Fatal(string(got), e)
	}
}

func TestNativeTurnsRejectAtomic(t *testing.T) {
	var l ActivityLedger
	targets := map[string]string{"agent": "thread"}
	now := time.Unix(100, 0)
	l.Start("甲", "thread", time.Unix(5, 0))
	original, _ := l.ExportTurns("甲", targets)
	invalid := []string{
		"", "null", "{}", "[null]", "[][]", "[{", "[]x", strings.Repeat(" ", 128<<10) + "[]",
		`[{"target":"agent","start":1},{}]`,
		`[{"target":"agent","start":1,"end":null,"extra":false}]`,
		`[{"target":"agent","Start":1}]`,
		`[{"target":"agent","target":"agent","start":1}]`,
		`[{"target":"agent","start":1,"\u0073tart":1}]`,
		`[{"target":"agent","start":1,"end":null,"end":1}]`,
		`[{"target":"agent"}]`, `[{"start":1}]`, `[{"target":"thread","start":1}]`,
		`[{"target":false,"start":1}]`, `[{"target":"\ud800","start":1}]`,
		`[{"target":"agent","start":null}]`, `[{"target":"agent","start":false}]`,
		`[{"target":"agent","start":"1"}]`, `[{"target":"agent","start":-0.1}]`,
		`[{"target":"agent","start":1e400}]`, `[{"target":"agent","start":100.01}]`,
		`[{"target":"agent","start":1,"end":0}]`, `[{"target":"agent","start":1,"end":101}]`,
		`[{"target":"agent","start":1,"end":true}]`, `[{"target":"agent","start":1,"end":"2"}]`,
		`[{"target":"agent","start":1},{"target":"agent","start":2}]`,
		`[{"target":"agent","start":1,"end":7},{"target":"agent","start":6,"end":8}]`,
		string([]byte{91, 34, 0xff, 34, 93}),
	}
	for i, raw := range invalid {
		if err := l.ImportTurns("甲", []byte(raw), targets, nil, now); err == nil {
			t.Fatalf("invalid case %d accepted", i)
		}
		if got, e := l.ExportTurns("甲", targets); e != nil || !bytes.Equal(got, original) {
			t.Fatalf("case %d changed the active ledger", i)
		}
	}
	for _, bad := range []map[string]string{{"agent": "thread", "other": "thread"}, {"agent": " "}, {"": "thread"}, {"a": "unknown"}} {
		if _, err := l.ExportTurns("甲", bad); err == nil {
			t.Fatalf("export accepted %v", bad)
		}
		if err := l.ImportTurns("甲", original, bad, nil, now); err == nil {
			t.Fatalf("import accepted %v", bad)
		}
	}
	for _, waiting := range [][]string{{"agent"}, {"thread", "thread"}} {
		if err := l.ImportTurns("甲", original, targets, waiting, now); err == nil {
			t.Fatal(waiting)
		}
	}
	if err := l.ImportTurns("", original, targets, nil, now); err == nil {
		t.Fatal("empty peer")
	}
	if _, err := l.ExportTurns(" ", targets); err == nil {
		t.Fatal("blank peer")
	}
	if err := l.ImportTurns("甲", original, targets, nil, time.Unix(turnTimeLimit, 0)); err == nil {
		t.Fatal("invalid clock")
	}
}
