package pcagent

// This file models the server-side SSH pairing material recovered from the
// original deployment. It deliberately only creates and validates local text
// and key material. It never invokes ssh, sshd, systemd, or a network.

import (
	"bytes"
	"crypto/ed25519"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	ComputeGatePath   = "/usr/local/sbin/compute-gate"
	PairCommentPrefix = "compute-pair-"
	StationComment    = "compute-station"
	SSHEd25519        = "ssh-ed25519"
)

var pairingIDPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

var errPairing = errors.New("invalid compute pairing material")

// PairingMaterial is the one-time client key returned by pair-file. PrivateKey
// is an OpenSSH PRIVATE KEY PEM block and must only be written to a protected
// client package. PublicKey is the authorized_keys-compatible public line.
type PairingMaterial struct {
	PairID      string
	PrivateKey  []byte
	PublicKey   string
	Fingerprint string
}

// PairingBundle is the local handoff between the recovered pair-file output,
// the one-time authorized_keys line and the pc-agent deployment manifest.
// It contains no open connection and does not write any of its fields. The
// caller still owns protecting PrivateKey and delivering the bundle.
type PairingBundle struct {
	Material      PairingMaterial
	AuthorizedKey string
	Identity      DeploymentIdentity
}

// BuildDeploymentIdentity binds generated public-key material to one exact
// installed gate route and a caller-held token. Only the token digest is kept
// in the returned identity. This is a local construction helper and never
// writes the identity file or performs SSH.
func BuildDeploymentIdentity(material PairingMaterial, socket string, token []byte, expiry *time.Time) (DeploymentIdentity, error) {
	var out DeploymentIdentity
	if !ValidGateSocketRoute(socket) || !pairingIDPattern.MatchString(material.PairID) || len(token) == 0 {
		return out, errPairing
	}
	kind, blob, err := parsePublicKey(material.PublicKey)
	if err != nil || kind != SSHEd25519 {
		return out, errPairing
	}
	fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(sha256Bytes(blob))
	if material.Fingerprint != fingerprint {
		return out, errPairing
	}
	var expiresAt string
	if expiry != nil {
		if expiry.IsZero() {
			return out, errPairing
		}
		expiresAt = expiry.UTC().Format(time.RFC3339)
	}
	sum := sha256.Sum256(token)
	out = DeploymentIdentity{
		Version:        DeploymentIdentityVersion,
		Socket:         socket,
		PairID:         material.PairID,
		KeyFingerprint: fingerprint,
		TokenSHA256:    fmt.Sprintf("%x", sum[:]),
		ExpiresAt:      expiresAt,
	}
	if err := out.validateShape(); err != nil {
		return DeploymentIdentity{}, err
	}
	return out, nil
}

// Ed25519PublicKeyFingerprint validates one canonical OpenSSH ed25519 public
// key line and returns its OpenSSH SHA-256 fingerprint. Host keys in a
// pair-file use this same representation. Comments and additional fields are
// rejected so a pinned value can be compared byte-for-byte by an installer.
func Ed25519PublicKeyFingerprint(publicKey string) (string, error) {
	if strings.ContainsAny(publicKey, "\r\n\x00") {
		return "", errPairing
	}
	fields := strings.Fields(publicKey)
	if len(fields) != 2 || fields[0] != SSHEd25519 {
		return "", errPairing
	}
	kind, blob, err := parsePublicKey(publicKey)
	if err != nil || kind != SSHEd25519 {
		return "", errPairing
	}
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sha256Bytes(blob)), nil
}

// BuildPairingBundle creates all local pairing artifacts as one validated
// unit. It remains an offline material library. The authorized_keys line and
// identity are returned for an explicit installer transaction to consume.
func BuildPairingBundle(pairID, socket string, token []byte, expiry *time.Time, random io.Reader) (PairingBundle, error) {
	material, err := GeneratePairingMaterial(pairID, random)
	if err != nil {
		return PairingBundle{}, err
	}
	authorizedKey, err := PairAuthorizedKeyLine(pairID, material.PublicKey, expiry)
	if err != nil {
		return PairingBundle{}, err
	}
	identity, err := BuildDeploymentIdentity(material, socket, token, expiry)
	if err != nil {
		return PairingBundle{}, err
	}
	return PairingBundle{Material: material, AuthorizedKey: authorizedKey, Identity: identity}, nil
}

// GeneratePairingMaterial creates an ed25519 key in the same wire format used
// by ssh-keygen. The caller supplies pairID and may inject a deterministic
// reader for tests. A nil reader uses crypto/rand.Reader.
func GeneratePairingMaterial(pairID string, random io.Reader) (PairingMaterial, error) {
	if !pairingIDPattern.MatchString(pairID) {
		return PairingMaterial{}, errPairing
	}
	if random == nil {
		random = cryptorand.Reader
	}
	public, private, err := ed25519.GenerateKey(random)
	if err != nil {
		return PairingMaterial{}, err
	}
	keyBlob, err := marshalEd25519Public(public)
	if err != nil {
		return PairingMaterial{}, err
	}
	fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(sha256Bytes(keyBlob))
	privatePEM, err := marshalOpenSSHPrivate(private, public, random)
	if err != nil {
		return PairingMaterial{}, err
	}
	return PairingMaterial{
		PairID:      pairID,
		PrivateKey:  privatePEM,
		PublicKey:   SSHEd25519 + " " + base64.StdEncoding.EncodeToString(keyBlob),
		Fingerprint: fingerprint,
	}, nil
}

// PairAuthorizedKeyLine builds the root-owned one-time authorized_keys line.
// A nil expiry produces the original forever sentinel behavior. The key is
// still one-use because the register flow removes the line after success.
func PairAuthorizedKeyLine(pairID, publicKey string, expiry *time.Time) (string, error) {
	if !pairingIDPattern.MatchString(pairID) {
		return "", errPairing
	}
	kind, blob, err := parsePublicKey(publicKey)
	if err != nil || kind != SSHEd25519 {
		return "", errPairing
	}
	line := fmt.Sprintf(`restrict,command="%s --pair %s"`, ComputeGatePath, pairID)
	if expiry != nil {
		if expiry.IsZero() {
			return "", errPairing
		}
		line += fmt.Sprintf(`,expiry-time="%s"`, expiry.Format("20060102150405"))
	}
	line += " " + SSHEd25519 + " " + base64.StdEncoding.EncodeToString(blob) + " " + PairCommentPrefix + pairID
	return line, nil
}

// StationAuthorizedKeyLine builds a long-lived or expiring station line. Slot
// one keeps the original compute-station comment. Slots two and three use the
// suffixes recorded by the deployment.
func StationAuthorizedKeyLine(publicKey string, slot int, expiry *time.Time) (string, error) {
	if slot < 1 || slot > 3 {
		return "", errPairing
	}
	kind, blob, err := parsePublicKey(publicKey)
	if err != nil || kind != SSHEd25519 {
		return "", errPairing
	}
	line := fmt.Sprintf(`restrict,command="%s"`, ComputeGatePath)
	if expiry != nil {
		if expiry.IsZero() {
			return "", errPairing
		}
		line += fmt.Sprintf(`,expiry-time="%s"`, expiry.Format("20060102150405"))
	}
	comment := StationComment
	if slot != 1 {
		comment += "-" + strconv.Itoa(slot)
	}
	return line + " " + SSHEd25519 + " " + base64.StdEncoding.EncodeToString(blob) + " " + comment, nil
}

// ComputeAuthorizedKey describes a parsed line from the root-owned key file.
// Options are kept as raw text for audit display, while role and pairID are
// derived only after the exact command shape has been checked.
type ComputeAuthorizedKey struct {
	Options   string
	Kind      string
	Blob      string
	Comment   string
	PairID    string
	Slot      int
	ExpiresAt *time.Time
}

// ParseComputeAuthorizedKey parses one line and rejects arbitrary key types,
// malformed options, duplicate fields and trailing data. It accepts only the
// two command forms emitted by PairAuthorizedKeyLine and
// StationAuthorizedKeyLine.
func ParseComputeAuthorizedKey(line string) (ComputeAuthorizedKey, error) {
	var out ComputeAuthorizedKey
	if strings.ContainsAny(line, "\r\n\x00") {
		return out, errPairing
	}
	fields, ok := splitAuthorizedFields(line)
	if !ok || len(fields) < 3 {
		return out, errPairing
	}
	keyIndex := -1
	for i, field := range fields {
		if field == SSHEd25519 {
			keyIndex = i
			break
		}
	}
	if keyIndex < 1 || keyIndex+1 >= len(fields) || keyIndex > 1 {
		return out, errPairing
	}
	if keyIndex+2 < len(fields) {
		if len(fields) != keyIndex+3 {
			return out, errPairing
		}
	}
	blob, err := base64.StdEncoding.DecodeString(fields[keyIndex+1])
	if err != nil || !validEd25519PublicBlob(blob) {
		return out, errPairing
	}
	comment := ""
	if keyIndex+2 < len(fields) {
		comment = fields[keyIndex+2]
	}
	options := fields[0]
	parsedExpiry, role, pairID, slot, ok := parseComputeOptions(options, comment)
	if !ok {
		return out, errPairing
	}
	out = ComputeAuthorizedKey{Options: options, Kind: SSHEd25519, Blob: fields[keyIndex+1], Comment: comment,
		PairID: pairID, Slot: slot, ExpiresAt: parsedExpiry}
	if role == "" {
		return ComputeAuthorizedKey{}, errPairing
	}
	return out, nil
}

func parseComputeOptions(options, comment string) (*time.Time, string, string, int, bool) {
	if !strings.HasPrefix(options, "restrict,command=\"") || !strings.HasSuffix(options, "\"") && !strings.Contains(options, `",expiry-time="`) {
		return nil, "", "", 0, false
	}
	const commandPrefix = `restrict,command="`
	rest := strings.TrimPrefix(options, commandPrefix)
	commandEnd := strings.Index(rest, `"`)
	if commandEnd < 0 {
		return nil, "", "", 0, false
	}
	command := rest[:commandEnd]
	rest = rest[commandEnd+1:]
	var expiry *time.Time
	if rest != "" {
		if !strings.HasPrefix(rest, `,expiry-time="`) || !strings.HasSuffix(rest, `"`) {
			return nil, "", "", 0, false
		}
		value := strings.TrimSuffix(strings.TrimPrefix(rest, `,expiry-time="`), `"`)
		if len(value) != 14 {
			return nil, "", "", 0, false
		}
		parsed, err := time.ParseInLocation("20060102150405", value, time.Local)
		if err != nil {
			return nil, "", "", 0, false
		}
		expiry = &parsed
	}
	if !strings.HasPrefix(command, ComputeGatePath) || (command != ComputeGatePath && !strings.HasPrefix(command, ComputeGatePath+" --pair ")) {
		return nil, "", "", 0, false
	}
	if command == ComputeGatePath {
		if comment == StationComment {
			return expiry, "station", "", 1, true
		}
		if strings.HasPrefix(comment, StationComment+"-") {
			n, err := strconv.Atoi(strings.TrimPrefix(comment, StationComment+"-"))
			if err == nil && n >= 2 && n <= 3 && strconv.Itoa(n) == strings.TrimPrefix(comment, StationComment+"-") {
				return expiry, "station", "", n, true
			}
		}
		return nil, "", "", 0, false
	}
	pairID := strings.TrimPrefix(command, ComputeGatePath+" --pair ")
	if !pairingIDPattern.MatchString(pairID) || comment != PairCommentPrefix+pairID {
		return nil, "", "", 0, false
	}
	return expiry, "pair", pairID, 0, true
}

// ValidatePairAuthorizedKeyLine checks role, pair id, key and expiry. A zero
// now uses the local clock, so callers cannot accidentally skip expiration.
func ValidatePairAuthorizedKeyLine(line, pairID string, now time.Time) error {
	if !pairingIDPattern.MatchString(pairID) {
		return errPairing
	}
	entry, err := ParseComputeAuthorizedKey(line)
	if err != nil || entry.PairID != pairID || entry.Slot != 0 {
		return errPairing
	}
	// A nil expiry is the original COMPUTE_PAIR_FOREVER sentinel. The key is
	// still single-use because the root registration flow removes the line.
	if entry.ExpiresAt == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	if !now.Before(*entry.ExpiresAt) {
		return errPairing
	}
	return nil
}

// ValidateStationAuthorizedKeyLine checks a long-lived station line and its
// optional expiry. It does not make a network connection.
func ValidateStationAuthorizedKeyLine(line string, slot int, now time.Time) error {
	entry, err := ParseComputeAuthorizedKey(line)
	if err != nil || entry.PairID != "" || entry.Slot != slot {
		return errPairing
	}
	if entry.ExpiresAt != nil {
		if now.IsZero() {
			now = time.Now()
		}
		if !now.Before(*entry.ExpiresAt) {
			return errPairing
		}
	}
	return nil
}

func parsePublicKey(text string) (string, []byte, error) {
	if strings.ContainsAny(text, "\r\n\x00") {
		return "", nil, errPairing
	}
	fields := strings.Fields(text)
	if len(fields) < 2 || fields[0] != SSHEd25519 {
		return "", nil, errPairing
	}
	blob, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil || !validEd25519PublicBlob(blob) {
		return "", nil, errPairing
	}
	return fields[0], blob, nil
}

func marshalEd25519Public(public ed25519.PublicKey) ([]byte, error) {
	if len(public) != ed25519.PublicKeySize {
		return nil, errPairing
	}
	var out bytes.Buffer
	writeSSHString(&out, []byte(SSHEd25519))
	writeSSHString(&out, public)
	return out.Bytes(), nil
}

func validEd25519PublicBlob(blob []byte) bool {
	if len(blob) != 4+len(SSHEd25519)+4+ed25519.PublicKeySize {
		return false
	}
	if binary.BigEndian.Uint32(blob[:4]) != uint32(len(SSHEd25519)) || string(blob[4:4+len(SSHEd25519)]) != SSHEd25519 {
		return false
	}
	offset := 4 + len(SSHEd25519)
	return binary.BigEndian.Uint32(blob[offset:offset+4]) == ed25519.PublicKeySize
}

func marshalOpenSSHPrivate(private ed25519.PrivateKey, public ed25519.PublicKey, random io.Reader) ([]byte, error) {
	if len(private) != ed25519.PrivateKeySize || len(public) != ed25519.PublicKeySize {
		return nil, errPairing
	}
	if random == nil {
		random = cryptorand.Reader
	}
	var check [4]byte
	if _, err := io.ReadFull(random, check[:]); err != nil {
		return nil, err
	}
	pubBlob, err := marshalEd25519Public(public)
	if err != nil {
		return nil, err
	}
	var privateBody bytes.Buffer
	privateBody.Write(check[:])
	privateBody.Write(check[:])
	writeSSHString(&privateBody, []byte(SSHEd25519))
	writeSSHString(&privateBody, public)
	writeSSHString(&privateBody, private)
	writeSSHString(&privateBody, nil)
	for n := 1; privateBody.Len()%8 != 0; n++ {
		privateBody.WriteByte(byte(n))
	}
	var encoded bytes.Buffer
	encoded.WriteString("openssh-key-v1\x00")
	writeSSHString(&encoded, []byte("none"))
	writeSSHString(&encoded, []byte("none"))
	writeSSHString(&encoded, nil)
	binary.Write(&encoded, binary.BigEndian, uint32(1))
	writeSSHString(&encoded, pubBlob)
	writeSSHString(&encoded, privateBody.Bytes())
	return pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: encoded.Bytes()}), nil
}

func writeSSHString(w io.Writer, data []byte) {
	_ = binary.Write(w, binary.BigEndian, uint32(len(data)))
	_, _ = w.Write(data)
}

func sha256Bytes(data []byte) []byte {
	sum := sha256.Sum256(data)
	return sum[:]
}

// splitAuthorizedFields is a small authorized_keys lexer. It preserves quoted
// command options and rejects escapes, empty fields and unclosed quotes.
func splitAuthorizedFields(line string) ([]string, bool) {
	var fields []string
	var current strings.Builder
	inQuote := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case ch == '"':
			inQuote = !inQuote
			current.WriteByte(ch)
		case ch == '\\':
			return nil, false
		case ch == ' ' || ch == '\t':
			if inQuote {
				current.WriteByte(ch)
			} else if current.Len() > 0 {
				fields = append(fields, current.String())
				current.Reset()
			}
		default:
			current.WriteByte(ch)
		}
	}
	if inQuote {
		return nil, false
	}
	if current.Len() > 0 {
		fields = append(fields, current.String())
	}
	return fields, len(fields) > 0
}
