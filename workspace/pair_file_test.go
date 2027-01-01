package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"wscompute/pcagent"
)

func TestBuildPairFileReturnsBoundMaterialWithoutWritingFiles(t *testing.T) {
	token := []byte("one-time-installer-token")
	q := PairFileRequest{
		PairID: "0123456789abcdef",
		User:   "ws01c",
		Host:   "station.example",
		Port:   2200,
		Socket: "/run/workspace-compute/ws01/gate.sock",
		Token:  token,
		Random: bytes.NewReader(bytes.Repeat([]byte{0x42}, 64)),
	}
	got, err := BuildPairFile(q)
	if err != nil {
		t.Fatal(err)
	}
	if got.V != 1 || got.User != q.User || got.Host != q.Host || got.Port != q.Port || got.PairID != q.PairID {
		t.Fatalf("metadata=%+v", got)
	}
	if got.Expires != "9999-12-31T23:59:59Z" || !strings.HasPrefix(got.Key, "-----BEGIN OPENSSH PRIVATE KEY-----") {
		t.Fatalf("key/expiry=%q %q", got.Key, got.Expires)
	}
	if !strings.HasPrefix(got.PublicKey, "ssh-ed25519 ") || !strings.HasPrefix(got.Fingerprint, "SHA256:") {
		t.Fatalf("public material=%+v", got)
	}
	if err := pcagent.ValidatePairAuthorizedKeyLine(got.AuthorizedKey, got.PairID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := got.Identity.ValidateForSocket(q.Socket, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !got.Identity.VerifyToken(token) || got.Identity.VerifyToken([]byte("wrong-token")) {
		t.Fatal("token binding failed")
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, token) {
		t.Fatal("clear-text token leaked into pair-file payload")
	}
}

func TestBuildPairFileUsesExplicitExpiryAndDefaultsSSHPort(t *testing.T) {
	expires := time.Date(2032, 4, 5, 6, 7, 8, 0, time.FixedZone("test", 8*60*60))
	got, err := BuildPairFile(PairFileRequest{
		PairID: "0123456789abcdef",
		User:   "ws08c",
		Host:   "141.98.17.117",
		Socket: "/run/workspace-compute/ws08/gate-3.sock",
		Token:  []byte("token"),
		Expiry: &expires,
		Random: bytes.NewReader(bytes.Repeat([]byte{0x21}, 64)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Port != 22 || got.Expires != "2032-04-04T22:07:08Z" {
		t.Fatalf("got=%+v", got)
	}
	if !strings.Contains(got.AuthorizedKey, `expiry-time="20320405060708"`) {
		t.Fatal(got.AuthorizedKey)
	}
}

func TestBuildPairFileRejectsUnsafeMetadata(t *testing.T) {
	base := PairFileRequest{
		PairID: "0123456789abcdef",
		User:   "ws01c",
		Host:   "station.example",
		Socket: "/run/workspace-compute/ws01/gate.sock",
		Token:  []byte("token"),
	}
	bad := []PairFileRequest{
		func() PairFileRequest { q := base; q.User = "ws 01c"; return q }(),
		func() PairFileRequest { q := base; q.Host = "station.example\n"; return q }(),
		func() PairFileRequest { q := base; q.Port = -1; return q }(),
		func() PairFileRequest { q := base; q.Port = 65536; return q }(),
		func() PairFileRequest { q := base; q.Socket = "/tmp/gate.sock"; return q }(),
		func() PairFileRequest { q := base; q.Token = nil; return q }(),
		func() PairFileRequest { q := base; q.Expiry = new(time.Time); return q }(),
		func() PairFileRequest { q := base; q.PairID = "bad"; return q }(),
	}
	for i, q := range bad {
		if _, err := BuildPairFile(q); !errors.Is(err, ErrInvalid) {
			t.Fatalf("case %d accepted: %v", i, err)
		}
	}
}

func TestBuildPairFileBindsOptionalHostKey(t *testing.T) {
	// This is a valid ed25519 host public line with a deterministic blob.
	hostKey := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	fp, err := pcagent.Ed25519PublicKeyFingerprint(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	got, err := BuildPairFile(PairFileRequest{
		PairID: "0123456789abcdef", User: "ws01c", Host: "station.example",
		Socket: "/run/workspace-compute/ws01/gate.sock", Token: []byte("token"),
		HostKey: hostKey, HostFingerprint: fp,
		Random: bytes.NewReader(bytes.Repeat([]byte{0x42}, 64)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.HostKey != hostKey || got.HostFingerprint != fp {
		t.Fatalf("host pin lost: %+v", got)
	}
	bad := PairFileRequest{
		PairID: "0123456789abcdef", User: "ws01c", Host: "station.example",
		Socket: "/run/workspace-compute/ws01/gate.sock", Token: []byte("token"),
		HostKey: hostKey, HostFingerprint: "SHA256:tampered",
	}
	if _, err := BuildPairFile(bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("tampered host pin accepted: %v", err)
	}
}
