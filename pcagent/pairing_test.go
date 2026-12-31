package pcagent

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestGeneratePairingMaterialProducesOpenSSHKey(t *testing.T) {
	seed := bytes.NewReader(bytes.Repeat([]byte{0x42}, 64))
	material, err := GeneratePairingMaterial("0123456789abcdef", seed)
	if err != nil {
		t.Fatal(err)
	}
	if material.PairID != "0123456789abcdef" || !strings.HasPrefix(string(material.PrivateKey), "-----BEGIN OPENSSH PRIVATE KEY-----") {
		t.Fatalf("material=%+v", material)
	}
	if !strings.HasPrefix(material.Fingerprint, "SHA256:") || !strings.HasPrefix(material.PublicKey, "ssh-ed25519 ") {
		t.Fatalf("public=%q fingerprint=%q", material.PublicKey, material.Fingerprint)
	}
	if _, _, err := parsePublicKey(material.PublicKey); err != nil {
		t.Fatal(err)
	}

	// OpenSSH on the host should be able to read the generated private key. The
	// check is skipped only when the optional executable is absent.
	if runtime.GOOS == "windows" {
		t.Skip("Windows ACLs do not preserve private-key mode bits in this portable test")
	}
	sshKeygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("ssh-keygen unavailable")
	}
	tmp := t.TempDir()
	key := filepath.Join(tmp, "key")
	if err := os.WriteFile(key, material.PrivateKey, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(sshKeygen, "-y", "-f", key)
	got, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ssh-keygen -y: %v: %s", err, got)
	}
	if strings.TrimSpace(string(got)) != material.PublicKey {
		t.Fatalf("public mismatch got=%q want=%q", got, material.PublicKey)
	}
}

func TestPairAndStationAuthorizedKeyLines(t *testing.T) {
	material, err := GeneratePairingMaterial("0123456789abcdef", bytes.NewReader(bytes.Repeat([]byte{0x21}, 64)))
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Date(2032, 4, 5, 6, 7, 8, 0, time.Local)
	pair, err := PairAuthorizedKeyLine(material.PairID, material.PublicKey, &expires)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pair, `command="/usr/local/sbin/compute-gate --pair 0123456789abcdef"`) || !strings.HasSuffix(pair, " compute-pair-0123456789abcdef") {
		t.Fatal(pair)
	}
	parsed, err := ParseComputeAuthorizedKey(pair)
	if err != nil || parsed.PairID != material.PairID || parsed.Slot != 0 || parsed.ExpiresAt == nil {
		t.Fatalf("parsed=%+v err=%v", parsed, err)
	}
	if err := ValidatePairAuthorizedKeyLine(pair, material.PairID, expires.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if ValidatePairAuthorizedKeyLine(pair, material.PairID, expires) == nil {
		t.Fatal("expired pair accepted")
	}
	forever, err := PairAuthorizedKeyLine(material.PairID, material.PublicKey, nil)
	if err != nil || ValidatePairAuthorizedKeyLine(forever, material.PairID, expires) != nil {
		t.Fatalf("forever pair rejected: %v", err)
	}

	station, err := StationAuthorizedKeyLine(material.PublicKey, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err = ParseComputeAuthorizedKey(station)
	if err != nil || parsed.Slot != 2 || parsed.PairID != "" || parsed.ExpiresAt != nil {
		t.Fatalf("station=%+v err=%v", parsed, err)
	}
	if err := ValidateStationAuthorizedKeyLine(station, 2, time.Now()); err != nil {
		t.Fatal(err)
	}
	if ValidateStationAuthorizedKeyLine(station, 1, time.Now()) == nil {
		t.Fatal("wrong station slot accepted")
	}
}

func TestAuthorizedKeyParserRejectsTampering(t *testing.T) {
	material, err := GeneratePairingMaterial("0123456789abcdef", bytes.NewReader(bytes.Repeat([]byte{0x11}, 64)))
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Hour)
	pair, err := PairAuthorizedKeyLine(material.PairID, material.PublicKey, &expires)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(pair, "compute-pair-0123456789abcdef", "compute-pair-012345678e", 1),
		strings.Replace(pair, `restrict,command="`, `command="`, 1),
		strings.Replace(pair, `,expiry-time="`, `,permitopen="`, 1),
		pair + " trailing",
	} {
		if _, err := ParseComputeAuthorizedKey(bad); err == nil {
			t.Fatalf("accepted tampered line %q", bad)
		}
	}
}
