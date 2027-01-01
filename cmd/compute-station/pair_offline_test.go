package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"wscompute/pcagent"
	"wscompute/workspace"
)

func writeOfflinePairFile(t *testing.T) string {
	t.Helper()
	pair, err := workspace.BuildPairFile(workspace.PairFileRequest{
		PairID: "0123456789abcdef", User: "ws01c", Host: "station.example",
		Socket: "/run/workspace-compute/ws01/gate.sock", Token: []byte("token"),
		Random: bytes.NewReader(bytes.Repeat([]byte{0x42}, 64)),
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(pair)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "pair.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDryRunPairValidatesWithoutCreatingState(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	old, had := os.LookupEnv(stateEnv)
	if err := os.Setenv(stateEnv, state); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if had {
			_ = os.Setenv(stateEnv, old)
		} else {
			_ = os.Unsetenv(stateEnv)
		}
	})
	if err := run([]string{"pair", "--dry-run", "--pair-file", writeOfflinePairFile(t)}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(state); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run created state directory: %v", err)
	}
}

func TestDryRunPairRejectsTamperedMetadata(t *testing.T) {
	path := writeOfflinePairFile(t)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["user"] = "root"
	raw, _ = json.Marshal(doc)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"pair", "--dry-run", "--pair-file", path}); err == nil {
		t.Fatal("tampered pair file accepted")
	}
}

func TestDryRunPairRejectsRelativePath(t *testing.T) {
	if err := run([]string{"pair", "--dry-run", "--pair-file", "relative.json"}); err == nil {
		t.Fatal("relative pair path accepted")
	}
}

func TestDryRunPairAcceptsAndChecksOptionalHostPin(t *testing.T) {
	path := writeOfflinePairFile(t)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	hostKey := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	fp, err := pcagent.Ed25519PublicKeyFingerprint(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	doc["hostKey"] = hostKey
	doc["hostFingerprint"] = fp
	raw, _ = json.Marshal(doc)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"pair", "--dry-run", "--pair-file", path}); err != nil {
		t.Fatal(err)
	}
	doc["hostFingerprint"] = "SHA256:tampered"
	raw, _ = json.Marshal(doc)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"pair", "--dry-run", "--pair-file", path}); err == nil {
		t.Fatal("tampered host pin accepted")
	}
	// BuildPairFile supplies the exact fingerprint and should pass through the
	// same strict dry-run validation.
	pair, err := workspace.BuildPairFile(workspace.PairFileRequest{
		PairID: "0123456789abcdef", User: "ws01c", Host: "station.example",
		Socket: "/run/workspace-compute/ws01/gate.sock", Token: []byte("token"),
		HostKey: hostKey, HostFingerprint: fp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if pair.HostFingerprint != fp {
		t.Fatal("host fingerprint was not retained")
	}
}
