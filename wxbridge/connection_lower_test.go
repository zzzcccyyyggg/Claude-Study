package wxbridge

import (
	"encoding/json"
	"testing"
	"unicode/utf8"

	"wscompute/workspace"
)

func TestRosterNameKeyMatchesOriginalLower(t *testing.T) {
	// outputLower uses the checked-in CPython 3.12 Unicode 15 tables.
	// Check every scalar mapping in batches, then both sides of each
	// sigma context range (cased, case-ignorable and adjacent characters).
	check := func(text string) {
		t.Helper()
		if got, want := workspace.RosterNameKey(text), outputLower(text); got != want {
			for i, r := range text {
				if workspace.RosterNameKey(string(r)) != outputLower(string(r)) {
					t.Fatalf("lowercase mismatch at byte %d for %U", i, r)
				}
			}
			t.Fatalf("contextual lowercase mismatch for %q", text)
		}
	}
	var chunk []rune
	for r := rune(0); r <= utf8.MaxRune; r++ {
		if !utf8.ValidRune(r) {
			continue
		}
		chunk = append(chunk, r)
		if len(chunk) == 1024 {
			check(string(chunk))
			chunk = chunk[:0]
		}
	}
	check(string(chunk))
	for _, span := range comparisonData.context {
		for _, r := range []rune{span.lo - 1, span.lo, span.hi, span.hi + 1} {
			check("AΣ" + string(r) + "A AΣ" + string(r) + " " + string(r) + "Σ")
		}
	}
}

func TestConnectionRosterLower(t *testing.T) {
	connect := func(text string) Connection {
		return Connect(ConnectionInput{Contacts: json.RawMessage(text), Environments: []string{"ws01"}})
	}
	for _, raw := range []string{
		`{"contacts":[{"name":"İstanbul"}],"groups":[{"name":"保留组","self":"助手","members":["甲"]},{"name":"i\u0307stanbul","self":"助手","members":["乙"]}]}`,
		`{"contacts":[{"name":"İstanbul"}],"groups":[{"name":"组","self":"助手","members":["@AΣ","aς"]}]}`,
		`{"contacts":[{"name":"İstanbul"}],"groups":[{"name":"组","self":"助手","members":["İ","＠i\u0307"]}]}`,
	} {
		c := connect(raw)
		if !c.ContactsBad || len(c.Peers) != 1 || c.Contact != "İstanbul" || c.Peers[0].Name != "İstanbul" {
			t.Fatal("invalid groups changed the private recipient or remained active", c)
		}
	}
	if c := connect(`{"contacts":[{"name":"AΣ"},{"name":"aς"}]}`); !c.ContactsBad || c.Contact == "AΣ" {
		t.Fatal("duplicate contacts became trusted", c)
	}
	const valid = `{"contacts":[{"name":"İstanbul","agent":"codex"},{"name":"istanbul","agent":"claude"}],"groups":[{"name":"组","self":"助手","members":["@AΣ","aσ"]}]}`
	c := connect(valid)
	if c.ContactsBad || len(c.Peers) != 3 || c.Peers[0].Name != "İstanbul" || c.Peers[0].Agent != "codex" ||
		c.Peers[1].Name != "istanbul" || c.Peers[1].Agent != "claude" ||
		len(c.Peers[2].Members) != 2 || c.Peers[2].Members[0] != "AΣ" || c.Peers[2].Members[1] != "aσ" {
		t.Fatal("distinct contacts or members were merged", c)
	}
	// A syntactically valid inventory still cannot grant an ambiguous OCR route.
	if _, err := NewFromControl([]byte(`{"contacts":[{"name":"İstanbul"},{"name":"istanbul"}]}`)); err == nil {
		t.Fatal("accepted two contacts with indistinguishable screen titles")
	}
}
