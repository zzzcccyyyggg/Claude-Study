package workspace

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestPairingLoopJournal(t *testing.T) {
	const port = 6768
	const browser = "Web client URL: http://127.0.0.1:6768/"
	offer := testInvitation(sampleEnvelope)
	full := browser + "\nPairing URL: " + offer
	for _, tc := range []struct {
		q      PairingJournal
		source string
		paired bool
	}{
		{PairingJournal{Recent: full, InvocationFailed: true}, "recent", true},
		{PairingJournal{Recent: browser, InvocationID: sampleInvocation, Current: full}, "recent", false},
		{PairingJournal{Recent: offer, InvocationID: sampleInvocation, Current: browser}, "invocation", false},
		{PairingJournal{InvocationID: " \t" + sampleInvocation + "\n", Current: full + strings.Repeat("\nnoise", 310)}, "invocation", true},
		{PairingJournal{InvocationID: sampleInvocation, Current: browser + "\n  Pairing URL: " + offer}, "invocation", false},
		{PairingJournal{Recent: full + "\nPairing URL: invalid"}, "recent", true},
		{PairingJournal{Recent: browser + "\norca://pair?other=" + offer}, "recent", false},
	} {
		got, err := ObservePairingJournal(port, tc.q)
		if err != nil || got != (AccessView{Port: port, Source: tc.source, Browser: true, Pairing: tc.paired}) {
			t.Fatal("unexpected startup decision", got, err)
		}
		serialized, err := json.Marshal(tc.q)
		if err != nil || string(serialized) != "{}" {
			t.Fatal("unfiltered snapshot exported")
		}
	}
}

func TestPairingLoopReadErrors(t *testing.T) {
	const port = 6768
	full := sampleEntries(port, testInvitation(sampleEnvelope))
	for _, q := range []PairingJournal{
		{RecentFailed: true, Recent: full, InvocationID: sampleInvocation, Current: full},
		{InvocationFailed: true, InvocationID: sampleInvocation, Current: full},
		{CurrentFailed: true, InvocationID: sampleInvocation, Current: full},
		{Current: full},
		{InvocationID: strings.ToUpper(sampleInvocation), Current: full},
		{InvocationID: sampleInvocation + "0", Current: full},
		{InvocationID: sampleInvocation, Current: "other: " + full},
	} {
		got, err := ObservePairingJournal(port, q)
		var fail *SetupError
		if got != (AccessView{}) || !errors.As(err, &fail) || fail.Code != 6 || fail.Step != "读取链接" || fail.Message != "读取链接失败" {
			t.Fatal("unexpected read failure", got, err)
		}
	}
	huge := strings.Repeat(".", (1<<20)+1)
	if _, err := ObservePairingJournal(port, PairingJournal{Recent: full, Current: huge}); err != nil {
		t.Fatal("unneeded fallback was evaluated")
	}
	if _, err := ObservePairingJournal(port, PairingJournal{InvocationID: sampleInvocation, Current: huge}); err != ErrInvalid {
		t.Fatal("unbounded fallback")
	}
	if _, err := New().PairingSample("ws01", "unknown"); err != ErrInvalid {
		t.Fatal("unknown observation")
	}
}
