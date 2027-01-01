package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNamedStations(t *testing.T) {
	dir := t.TempDir()
	auth, keys := filepath.Join(dir, "auth"), filepath.Join(dir, "keys")
	lines := "restrict,command=\"/example/gate\" ssh-ed25519 local compute-station:pine\n" +
		"restrict,command=\"/example/gate\" ssh-ed25519 office compute-station:cedar\n" +
		"restrict,command=\"/example/gate\" ssh-ed25519 legacy compute-station\n" +
		"restrict,command=\"/example/gate\" ssh-ed25519 unknown compute-station:../outside\n" +
		"restrict,command=\"/example/gate\" ssh-ed25519 pairing compute-pair-test\n"
	if err := os.WriteFile(keys, []byte(lines), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key, node, pair string
		reject          bool
	}{
		{"local", "pine", "", false}, {"office", "cedar", "", false},
		{"legacy", "", "", false}, {"pairing", "", "test", false},
		{"unknown", "", "", true}, {"missing", "", "", true},
		{"office\npublickey ssh-ed25519 local", "", "", true},
	} {
		if err := os.WriteFile(auth, []byte("publickey ssh-ed25519 "+tc.key+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		var node string
		pair, err := authenticatedMode(&node, auth, keys)
		if (err != nil) != tc.reject || node != tc.node || pair != tc.pair {
			t.Fatalf("%q: node=%q pair=%q err=%v", tc.key, node, pair, err)
		}
	}
}
