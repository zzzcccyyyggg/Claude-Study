package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wscompute/internal/recoveredstation/proto"
	"wscompute/pcagent"
)

func testPublicKey(t *testing.T, seed byte) string {
	t.Helper()
	material, err := pcagent.GeneratePairingMaterial("0123456789abcdef", bytes.NewReader(bytes.Repeat([]byte{seed}, 128)))
	if err != nil {
		t.Fatal(err)
	}
	return material.PublicKey
}

func keyToken(public string) string {
	return strings.Fields(public)[1]
}

func TestNamedStations(t *testing.T) {
	dir := t.TempDir()
	auth, keys := filepath.Join(dir, "auth"), filepath.Join(dir, "keys")
	local, office, legacy, unknown, pairing := testPublicKey(t, 1), testPublicKey(t, 2), testPublicKey(t, 3), testPublicKey(t, 4), testPublicKey(t, 5)
	lines := "restrict,command=\"/example/gate\" " + local + " compute-station:pine\n" +
		"restrict,command=\"/example/gate\" " + office + " compute-station:cedar\n" +
		"restrict,command=\"/example/gate\" " + legacy + " compute-station\n" +
		"restrict,command=\"/example/gate\" " + unknown + " compute-station:../outside\n" +
		"restrict,command=\"/example/gate\" " + pairing + " compute-pair-0123456789abcdef\n"
	if err := os.WriteFile(keys, []byte(lines), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key, node, pair string
		reject          bool
	}{
		{keyToken(local), "pine", "", false}, {keyToken(office), "cedar", "", false},
		{keyToken(legacy), "", "", false}, {keyToken(pairing), "", "0123456789abcdef", false},
		{keyToken(unknown), "", "", true}, {"missing", "", "", true},
		{keyToken(office) + "\npublickey ssh-ed25519 " + keyToken(local), "", "", true},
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
	if err := os.WriteFile(auth, []byte("publickey ssh-ed25519 malformed-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var node string
	if _, err := authenticatedMode(&node, auth, keys); err == nil {
		t.Fatal("accepted malformed ed25519 token")
	}
}

func TestValidStationStatus(t *testing.T) {
	base := proto.StationStatus{UsedMB: 2, LimitMB: 8, Tiers: []string{"task", "native"}}
	for _, tc := range []struct {
		name string
		edit func(*proto.StationStatus)
	}{
		{"valid", func(*proto.StationStatus) {}},
		{"negative used", func(s *proto.StationStatus) { s.UsedMB = -1 }},
		{"used over limit", func(s *proto.StationStatus) { s.UsedMB = 9 }},
		{"unknown tier", func(s *proto.StationStatus) { s.Tiers = []string{"task", "bogus"} }},
		{"duplicate tier", func(s *proto.StationStatus) { s.Tiers = []string{"task", "task"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := base
			got.Tiers = append([]string(nil), base.Tiers...)
			tc.edit(&got)
			if want := tc.name == "valid"; validStationStatus(got) != want {
				t.Fatalf("validStationStatus(%+v) = %v, want %v", got, validStationStatus(got), want)
			}
		})
	}
}
