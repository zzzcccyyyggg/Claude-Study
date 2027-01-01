package gate

import (
	"encoding/base64"
	"errors"
	"testing"

	"wscompute/pcagent"
)

func authFixtureKey(t *testing.T) string {
	t.Helper()
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if _, err := pcagent.Ed25519PublicKeyFingerprint(key); err != nil {
		t.Fatal(err)
	}
	return key
}

func TestAuthenticateComputeKeyMatchesPairAndStationComments(t *testing.T) {
	key := authFixtureKey(t)
	token := key[len("ssh-ed25519 "):]
	for _, tc := range []struct {
		comment string
		want    ComputeAuthorization
	}{
		{"compute-pair-0123456789abcdef", ComputeAuthorization{Mode: "pair", PairID: "0123456789abcdef"}},
		{"compute-station", ComputeAuthorization{Mode: "station"}},
		{"compute-station:pine", ComputeAuthorization{Mode: "station", Node: "pine"}},
		{"compute-station:cedar", ComputeAuthorization{Mode: "station", Node: "cedar"}},
		{"compute-station-2", ComputeAuthorization{Mode: "station"}},
	} {
		got, err := AuthenticateComputeKey("publickey ssh-ed25519 "+token, "restrict,command=\"compute-gate\" ssh-ed25519 "+token+" "+tc.comment)
		if err != nil || got != tc.want {
			t.Fatalf("%s got=%+v err=%v want=%+v", tc.comment, got, err, tc.want)
		}
	}
}

func TestAuthenticateComputeKeyRejectsAmbiguousAndMalformedInputs(t *testing.T) {
	key := authFixtureKey(t)
	token := key[len("ssh-ed25519 "):]
	other := base64.StdEncoding.EncodeToString(make([]byte, 32))
	cases := []struct {
		name string
		auth string
		keys string
	}{
		{"missing", "", "ssh-ed25519 " + token + " compute-station"},
		{"ambiguous", "publickey ssh-ed25519 " + token + "\npublickey ssh-ed25519 " + other, "ssh-ed25519 " + token + " compute-station"},
		{"unknown-comment", "publickey ssh-ed25519 " + token, "ssh-ed25519 " + token + " compute-station:unknown"},
		{"bad-pair-id", "publickey ssh-ed25519 " + token, "ssh-ed25519 " + token + " compute-pair-nope"},
		{"wrong-key", "publickey ssh-ed25519 " + other, "ssh-ed25519 " + token + " compute-station"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := AuthenticateComputeKey(tc.auth, tc.keys); !errors.Is(err, ErrComputeAuth) {
				t.Fatalf("accepted malformed authorization: %v", err)
			}
		})
	}
}

func TestAuthFieldKeepsQuotedOptionsTogether(t *testing.T) {
	first, rest := authField(`restrict,command="compute-gate --pair 0123456789abcdef" ssh-ed25519 key comment`)
	if first != `restrict,command="compute-gate --pair 0123456789abcdef"` || rest != "ssh-ed25519 key comment" {
		t.Fatalf("first=%q rest=%q", first, rest)
	}
}
