package pcagent

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func testIdentity(token []byte) DeploymentIdentity {
	sum := sha256.Sum256(token)
	return DeploymentIdentity{
		Version:        DeploymentIdentityVersion,
		Socket:         "/run/workspace-compute/ws01/gate.sock",
		PairID:         "0123456789abcdef",
		KeyFingerprint: "SHA256:abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNO=",
		TokenSHA256:    hex.EncodeToString(sum[:]),
	}
}

func writeIdentity(t *testing.T, d DeploymentIdentity, raw []byte) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "pc-agent.identity.json")
	if raw == nil {
		var err error
		raw, err = MarshalIdentity(d)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(name, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestLoadDeploymentIdentityAndVerifyToken(t *testing.T) {
	token := []byte("one-time-pair-token")
	path := writeIdentity(t, testIdentity(token), nil)
	d, err := LoadDeploymentIdentity(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ValidateForSocket(d.Socket, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !d.VerifyToken(token) || d.VerifyToken([]byte("wrong-token")) {
		t.Fatal("token digest verification failed")
	}
}

func TestDeploymentIdentityRejectsDuplicateAndUnknownFields(t *testing.T) {
	base := `{"v":1,"socket":"/run/workspace-compute/ws01/gate.sock","pairId":"0123456789abcdef","keyFingerprint":"SHA256:abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNO=","tokenSha256":"0000000000000000000000000000000000000000000000000000000000000000"}`
	for _, raw := range []string{
		`{"v":1,"v":1,"socket":"/run/workspace-compute/ws01/gate.sock","pairId":"0123456789abcdef","keyFingerprint":"SHA256:abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNO=","tokenSha256":"0000000000000000000000000000000000000000000000000000000000000000"}`,
		base[:len(base)-1] + `,"unknown":1}`,
	} {
		path := writeIdentity(t, DeploymentIdentity{}, []byte(raw))
		if _, err := LoadDeploymentIdentity(path); !errors.Is(err, ErrRefused) {
			t.Fatalf("identity error = %v, want ErrRefused", err)
		}
	}
}

func TestDeploymentIdentityRejectsSocketMismatchAndExpiry(t *testing.T) {
	d := testIdentity([]byte("expiry-token"))
	d.ExpiresAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	path := writeIdentity(t, d, nil)
	loaded, err := LoadDeploymentIdentity(path)
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(loaded.ValidateForSocket(loaded.Socket, time.Now()), ErrRefused) {
		t.Fatal("expired identity was accepted")
	}
	if !errors.Is(loaded.ValidateForSocket("/run/workspace-compute/ws01/gate-2.sock", time.Now()), ErrRefused) {
		t.Fatal("socket mismatch was accepted")
	}
}

func TestDeploymentIdentityRejectsInsecureFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows ACLs are checked by the installer, not FileMode")
	}
	path := writeIdentity(t, testIdentity([]byte("mode-token")), nil)
	if err := os.Chmod(path, 0644); err != nil {
		t.Skipf("chmod is unavailable: %v", err)
	}
	if _, err := LoadDeploymentIdentity(path); err == nil {
		t.Fatal("group-readable identity file was accepted")
	}
}
