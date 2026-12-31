package workspace

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestHomeBridgeTimeRange(t *testing.T) {
	for _, tc := range []struct{ stamp, control, card string }{
		{"9223372036854775808", "0", "0"},
		{"-9223372036854775808", "9223372036854775908", "null"},
		{"-9223372036854775807", "9223372036854775907", "null"},
		{"-999999900", "1000000000", "null"},
		{"-999999899", "999999999", "999999999"},
		{"1e3", "null", "null"},
		{"3.0", "null", "null"},
		{"true", "null", "null"},
		{"\"10\"", "null", "null"},
	} {
		raw := []byte(`{"state":"running","updatedAt":` + tc.stamp + `}`)
		check := func(value any, want string) {
			t.Helper()
			encoded, err := json.Marshal(value)
			if err != nil || !bytes.Contains(encoded, []byte(`"age":`+want+`}`)) || bytes.Count(encoded, []byte(`"age"`)) != 1 {
				t.Fatal(tc, err, string(encoded))
			}
		}
		check(ParseBridgeStatus(raw, 100), tc.control)
		check(FilterPanelHeartbeat(raw, 100), tc.card)
	}
}

func TestHomeBridgeExtraNumbers(t *testing.T) {
	raw := []byte(`{"state":"paused","why":"NaN","extra":[Infinity,-Infinity,NaN,"\"Infinity,\""],"contacts":NaN,"groups":2,"updatedAt":Infinity,"manual":true}`)
	src := bytes.Clone(raw)
	st := ParseBridgeStatus(raw, 101)
	if st.State != "paused" || st.Contacts != nil || st.Groups == nil || *st.Groups != 2 || st.Age != nil || st.Manual == nil || !*st.Manual || st.Why != nil || !bytes.Equal(raw, src) {
		t.Fatal(st, string(raw))
	}
	for _, bad := range []string{"1NaN", "Infinityx", "-NaN", "NaN0", "inf", "NAN", "NaN true", "{NaN:3}"} {
		if s := ParseBridgeStatus([]byte(`{"state":"paused","x":`+bad+"}"), 0); s.State != "unknown" {
			t.Fatal(bad, s)
		}
	}
}
